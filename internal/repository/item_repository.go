package repository

import (
	"fmt"

	"gorm.io/gorm"

	"secondbrain/internal/model"
)

type ItemRepository struct {
	db *gorm.DB
}

func NewItemRepository(db *gorm.DB) *ItemRepository {
	return &ItemRepository{db: db}
}

func (r *ItemRepository) Create(item *model.Item) (err error) {
	err = r.db.Create(item).Error
	if err != nil {
		err = fmt.Errorf("create item: %w", err)
		return err
	}

	return nil
}

func (r *ItemRepository) ListByUser(userID int64, limit int) (items []model.Item, err error) {
	err = r.db.
		Scopes(ByUser(userID)).
		Order("created_at DESC").
		Limit(limit).
		Find(&items).Error
	if err != nil {
		err = fmt.Errorf("list items: %w", err)
		return nil, err
	}

	return items, nil
}

func (r *ItemRepository) CountByUser(userID int64) (count int64, err error) {
	err = r.db.
		Model(&model.Item{}).
		Scopes(ByUser(userID)).
		Count(&count).Error
	if err != nil {
		err = fmt.Errorf("count items: %w", err)
		return 0, err
	}

	return count, nil
}

// GetByUser returns one item, only if it belongs to userID.
// Another user's item ID gives gorm.ErrRecordNotFound, the same as an ID that does not exist.
func (r *ItemRepository) GetByUser(userID int64, itemID uint) (item model.Item, err error) {
	err = r.db.
		Scopes(ByUser(userID)).
		Where("id = ?", itemID).
		Take(&item).Error
	if err != nil {
		err = fmt.Errorf("get item: %w", err)
		return item, err
	}

	return item, nil
}

// ByUser is a GORM scope: every query must be limited to one user,
// so one person can never see another person's items.
func ByUser(userID int64) func(db *gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("user_id = ?", userID)
	}
}
