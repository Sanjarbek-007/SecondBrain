package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/lib/pq"

	"secondbrain/internal/model"
)

// The methods in this file are used only by the background worker.
// They work across all users on purpose (the worker processes everyone's queue),
// so they do not use the ByUser scope. Never call them from user-facing code.

// ClaimPending atomically takes up to limit items that are ready for processing,
// marks them as processing and increments their attempt counter.
//
// An item is ready when:
//   - it is pending and its retry time has come (or it has none), or
//   - it is stuck in processing for longer than staleAfter (the worker crashed mid-item).
//
// FOR UPDATE SKIP LOCKED lets several workers run at once without taking the same item.
func (r *ItemRepository) ClaimPending(ctx context.Context, limit int, staleAfter time.Duration) (items []model.Item, err error) {
	now := time.Now()

	err = r.db.WithContext(ctx).Raw(`
		UPDATE items
		SET status = ?, locked_at = ?, attempts = attempts + 1, updated_at = ?
		WHERE id IN (
			SELECT id FROM items
			WHERE (status = ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?))
			   OR (status = ? AND locked_at < ?)
			ORDER BY id
			LIMIT ?
			FOR UPDATE SKIP LOCKED
		)
		RETURNING *`,
		model.ItemStatusProcessing, now, now,
		model.ItemStatusPending, now,
		model.ItemStatusProcessing, now.Add(-staleAfter),
		limit,
	).Scan(&items).Error
	if err != nil {
		err = fmt.Errorf("claim pending items: %w", err)
		return nil, err
	}

	return items, nil
}

// ProcessedItem is everything the worker produced for one item.
type ProcessedItem struct {
	ExtractedText string
	Summary       string
	Tags          []string
	Note          string // non-fatal problems, e.g. "page fetch failed, saved without page text"
	Chunks        []model.Chunk
}

// SaveProcessed stores the worker's result and replaces the item's chunks in one transaction,
// so search never sees a half-updated item.
func (r *ItemRepository) SaveProcessed(ctx context.Context, itemID uint, result ProcessedItem) (err error) {
	tx := r.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		err = fmt.Errorf("begin transaction: %w", tx.Error)
		return err
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()

	err = tx.Where("item_id = ?", itemID).Delete(&model.Chunk{}).Error
	if err != nil {
		err = fmt.Errorf("delete old chunks: %w", err)
		return err
	}

	if len(result.Chunks) > 0 {
		err = tx.Create(&result.Chunks).Error
		if err != nil {
			err = fmt.Errorf("create chunks: %w", err)
			return err
		}
	}

	now := time.Now()
	err = tx.Model(&model.Item{}).Where("id = ?", itemID).Updates(map[string]any{
		"extracted_text":  result.ExtractedText,
		"summary":         result.Summary,
		"tags":            pq.StringArray(result.Tags),
		"status":          model.ItemStatusProcessed,
		"last_error":      result.Note,
		"next_attempt_at": nil,
		"locked_at":       nil,
		"processed_at":    now,
	}).Error
	if err != nil {
		err = fmt.Errorf("update processed item: %w", err)
		return err
	}

	err = tx.Commit().Error
	if err != nil {
		err = fmt.Errorf("commit transaction: %w", err)
		return err
	}

	return nil
}

// MarkRetry puts the item back in the queue to be tried again at nextAttemptAt.
func (r *ItemRepository) MarkRetry(ctx context.Context, itemID uint, lastError string, nextAttemptAt time.Time) (err error) {
	err = r.db.WithContext(ctx).Model(&model.Item{}).Where("id = ?", itemID).Updates(map[string]any{
		"status":          model.ItemStatusPending,
		"last_error":      lastError,
		"next_attempt_at": nextAttemptAt,
		"locked_at":       nil,
	}).Error
	if err != nil {
		err = fmt.Errorf("mark item for retry: %w", err)
		return err
	}

	return nil
}

// MarkFailed gives up on the item. It stays saved, only processing stopped.
func (r *ItemRepository) MarkFailed(ctx context.Context, itemID uint, lastError string) (err error) {
	err = r.db.WithContext(ctx).Model(&model.Item{}).Where("id = ?", itemID).Updates(map[string]any{
		"status":          model.ItemStatusFailed,
		"last_error":      lastError,
		"next_attempt_at": nil,
		"locked_at":       nil,
	}).Error
	if err != nil {
		err = fmt.Errorf("mark item failed: %w", err)
		return err
	}

	return nil
}
