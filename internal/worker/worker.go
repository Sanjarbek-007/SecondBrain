// Package worker processes saved items in the background:
// fetches link pages, transcribes voice, runs OCR on photos, reads text documents,
// writes summaries and tags, and splits text into chunks with embeddings.
package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/pgvector/pgvector-go"

	"secondbrain/internal/fetcher"
	"secondbrain/internal/model"
	"secondbrain/internal/provider"
	"secondbrain/internal/repository"
)

const (
	pollInterval   = 3 * time.Second
	batchSize      = 10
	maxAttempts    = 5
	itemTimeout    = 10 * time.Minute // a long document embedded on a 2-CPU Space can take minutes; must stay below staleAfter
	staleAfter     = 15 * time.Minute // a processing item older than this is treated as crashed and re-claimed
	retryBaseDelay = time.Minute
	retryMaxDelay  = time.Hour

	maxTelegramFileBytes = 20 << 20 // Bot API getFile cannot download files bigger than 20 MB
	maxDocumentTextRunes = 200_000
)

// Providers are all optional. A nil provider means that step is skipped.
type Providers struct {
	Transcriber provider.Transcriber
	OCR         provider.OCR
	Summarizer  provider.Summarizer
	Embedder    provider.Embedder
}

type Worker struct {
	repo      *repository.ItemRepository
	fetcher   *fetcher.Fetcher
	api       *tgbotapi.BotAPI
	providers Providers
	http      *http.Client // for Telegram file downloads only (api.telegram.org, a trusted host)
}

func New(repo *repository.ItemRepository, pageFetcher *fetcher.Fetcher, api *tgbotapi.BotAPI, providers Providers) *Worker {
	return &Worker{
		repo:      repo,
		fetcher:   pageFetcher,
		api:       api,
		providers: providers,
		http:      &http.Client{Timeout: 60 * time.Second},
	}
}

// Run processes the queue until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	log.Printf("worker started: transcriber=%t ocr=%t summarizer=%t embedder=%t",
		w.providers.Transcriber != nil, w.providers.OCR != nil,
		w.providers.Summarizer != nil, w.providers.Embedder != nil)

	for {
		claimed, err := w.runBatch(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("worker batch failed: %v", err)
		}

		// A full batch means there is probably more work: go again right away.
		if claimed == batchSize && err == nil {
			continue
		}

		select {
		case <-ctx.Done():
			log.Printf("worker stopped")
			return
		case <-time.After(pollInterval):
		}
	}
}

func (w *Worker) runBatch(ctx context.Context) (claimed int, err error) {
	items, err := w.repo.ClaimPending(ctx, batchSize, staleAfter)
	if err != nil {
		return 0, err
	}

	for _, item := range items {
		if ctx.Err() != nil {
			// Shutting down: the remaining claimed items are re-claimed after staleAfter.
			return len(items), ctx.Err()
		}
		w.handleItem(ctx, item)
	}

	return len(items), nil
}

// handleItem processes one item and records the outcome: processed, retry later, or failed.
func (w *Worker) handleItem(ctx context.Context, item model.Item) {
	// Writes use their own context, so the outcome is saved even if ctx is cancelled mid-item.
	saveCtx, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelSave()

	// Attempts was already incremented by ClaimPending. Items re-claimed after a crash
	// can go past maxAttempts, so stop here instead of trying forever.
	if item.Attempts > maxAttempts {
		err := w.repo.MarkFailed(saveCtx, item.ID, "gave up after too many attempts")
		if err != nil {
			log.Printf("worker: item=%d mark failed: %v", item.ID, err)
		}
		return
	}

	itemCtx, cancel := context.WithTimeout(ctx, itemTimeout)
	result, err := w.process(itemCtx, item)
	cancel()

	// Start the save timeout only now: processing can take minutes (summaries, transcription),
	// and a timeout started before it would already be used up.
	saveCtx, cancelSave = context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelSave()

	if err == nil {
		err = w.repo.SaveProcessed(saveCtx, item.ID, result)
		if err != nil {
			log.Printf("worker: item=%d save result: %v", item.ID, err)
			// Fall through to the retry logic below with this error.
		} else {
			log.Printf("worker: item=%d type=%s processed chunks=%d", item.ID, item.Type, len(result.Chunks))
			return
		}
	}

	errText := err.Error()
	if item.Attempts >= maxAttempts {
		log.Printf("worker: item=%d failed for good after %d attempts: %s", item.ID, item.Attempts, errText)
		err = w.repo.MarkFailed(saveCtx, item.ID, errText)
		if err != nil {
			log.Printf("worker: item=%d mark failed: %v", item.ID, err)
		}
		return
	}

	nextAttemptAt := time.Now().Add(retryDelay(item.Attempts))
	log.Printf("worker: item=%d attempt %d failed, retry at %s: %s",
		item.ID, item.Attempts, nextAttemptAt.Format(time.RFC3339), errText)
	err = w.repo.MarkRetry(saveCtx, item.ID, errText, nextAttemptAt)
	if err != nil {
		log.Printf("worker: item=%d mark retry: %v", item.ID, err)
	}
}

// process does the actual work for one item. It does not write to the database.
//
// Extraction steps (page fetch, transcription, OCR, document download) can fail for reasons
// that go away (network, provider outage), so they return an error to be retried. We stop
// retrying and process the item with what we have, so the user's own text and caption still
// become searchable, when:
//   - the error is permanent (e.g. the page returns 404), retrying would only waste time, or
//   - this is the last attempt.
//
// Summary and embedding errors are always retried.
func (w *Worker) process(ctx context.Context, item model.Item) (result repository.ProcessedItem, err error) {
	lastAttempt := item.Attempts >= maxAttempts
	var notes []string

	extracted, err := w.extractText(ctx, item)
	if err != nil {
		permanent := errors.Is(err, fetcher.ErrPermanent)
		if !permanent && !lastAttempt {
			return result, err
		}
		notes = append(notes, "extraction failed, saved without it: "+err.Error())
		extracted = ""
	}
	result.ExtractedText = extracted

	fullText := joinNonEmpty("\n\n", item.Text, item.URL, extracted)
	if strings.TrimSpace(fullText) == "" {
		// Nothing to summarize or search, e.g. a photo with no caption and no OCR provider yet.
		result.Note = strings.Join(notes, "; ")
		return result, nil
	}

	if w.providers.Summarizer != nil {
		summary, err := w.providers.Summarizer.Summarize(ctx, fullText)
		if err != nil {
			err = fmt.Errorf("summarize: %w", err)
			return result, err
		}
		result.Summary = strings.TrimSpace(summary.Summary)
		result.Tags = normalizeTags(summary.Tags)
	}

	texts := splitIntoChunks(fullText, chunkSizeRunes, chunkOverlapRunes)

	var vectors [][]float32
	if w.providers.Embedder != nil && len(texts) > 0 {
		vectors, err = w.providers.Embedder.Embed(ctx, texts)
		if err != nil {
			err = fmt.Errorf("embed chunks: %w", err)
			return result, err
		}
		if len(vectors) != len(texts) {
			err = fmt.Errorf("embed chunks: got %d vectors for %d texts", len(vectors), len(texts))
			return result, err
		}
	}

	for i, text := range texts {
		chunk := model.Chunk{
			ItemID:     item.ID,
			UserID:     item.UserID,
			ChunkIndex: i,
			Content:    text,
		}
		if vectors != nil {
			vector := pgvector.NewVector(vectors[i])
			chunk.Embedding = &vector
		}
		result.Chunks = append(result.Chunks, chunk)
	}

	result.Note = strings.Join(notes, "; ")
	return result, nil
}

// extractText gets the text that is not in the message itself: page text, transcript, OCR, file text.
// It returns "" without error when there is nothing to extract or no provider for this type yet.
func (w *Worker) extractText(ctx context.Context, item model.Item) (text string, err error) {
	switch item.Type {
	case model.ItemTypeLink:
		page, err := w.fetcher.Fetch(ctx, item.URL)
		if err != nil {
			return "", err
		}
		text = joinNonEmpty("\n\n", page.Title, page.Text)
		return text, nil

	case model.ItemTypeVoice:
		if w.providers.Transcriber == nil {
			return "", nil
		}
		audio, err := w.downloadTelegramFile(ctx, item.FileID)
		if err != nil {
			return "", err
		}
		text, err = w.providers.Transcriber.Transcribe(ctx, audio, item.MimeType)
		if err != nil {
			err = fmt.Errorf("transcribe: %w", err)
			return "", err
		}
		return strings.TrimSpace(text), nil

	case model.ItemTypePhoto:
		// Telegram re-encodes photos sent as "photo" (not as file) to JPEG.
		return w.ocrTelegramImage(ctx, item.FileID, "image/jpeg")

	case model.ItemTypeDocument:
		// Images sent "as file" (no compression, e.g. a full-quality screenshot) are still images:
		// read them with OCR like normal photos, using the file's own type (png, webp, ...).
		if isImageDocument(item.MimeType, item.FileName) {
			mimeType := item.MimeType
			if !strings.HasPrefix(mimeType, "image/") {
				mimeType = "image/jpeg"
			}
			return w.ocrTelegramImage(ctx, item.FileID, mimeType)
		}

		// Plain-text documents. PDF and Office files need a parser (later step).
		if !isTextDocument(item.MimeType, item.FileName) {
			return "", nil
		}
		data, err := w.downloadTelegramFile(ctx, item.FileID)
		if err != nil {
			return "", err
		}
		text = strings.TrimSpace(strings.ToValidUTF8(string(data), ""))
		runes := []rune(text)
		if len(runes) > maxDocumentTextRunes {
			text = string(runes[:maxDocumentTextRunes])
		}
		return text, nil

	default:
		return "", nil
	}
}

// ocrTelegramImage downloads an image the user sent and reads its text.
// It returns "" without error when no OCR provider is configured yet.
func (w *Worker) ocrTelegramImage(ctx context.Context, fileID string, mimeType string) (text string, err error) {
	if w.providers.OCR == nil {
		return "", nil
	}

	image, err := w.downloadTelegramFile(ctx, fileID)
	if err != nil {
		return "", err
	}

	text, err = w.providers.OCR.ExtractText(ctx, image, mimeType)
	if err != nil {
		err = fmt.Errorf("ocr: %w", err)
		return "", err
	}

	return strings.TrimSpace(text), nil
}

// downloadTelegramFile downloads a file the user sent, by its file_id.
//
// The download URL contains the bot token (https://api.telegram.org/file/bot<TOKEN>/...).
// Go's HTTP errors include the URL, so we strip it: these errors end up in logs and in
// items.last_error, and the token must never appear there.
func (w *Worker) downloadTelegramFile(ctx context.Context, fileID string) (data []byte, err error) {
	if fileID == "" {
		err = fmt.Errorf("download telegram file: empty file id")
		return nil, err
	}

	file, err := w.api.GetFile(tgbotapi.FileConfig{FileID: fileID})
	if err != nil {
		// The Bot API request URL also contains the token, strip it the same way.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		err = fmt.Errorf("get telegram file info: %w", err)
		return nil, err
	}
	if file.FileSize > maxTelegramFileBytes {
		err = fmt.Errorf("telegram file is too big to download: %d bytes", file.FileSize)
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, file.Link(w.api.Token), nil)
	if err != nil {
		err = fmt.Errorf("download telegram file: build request failed")
		return nil, err
	}

	resp, err := w.http.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // drop the URL that contains the token
		}
		err = fmt.Errorf("download telegram file: %w", err)
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("download telegram file: unexpected status %d", resp.StatusCode)
		return nil, err
	}

	data, err = io.ReadAll(io.LimitReader(resp.Body, maxTelegramFileBytes+1))
	if err != nil {
		err = fmt.Errorf("download telegram file: read body: %w", err)
		return nil, err
	}
	if len(data) > maxTelegramFileBytes {
		err = fmt.Errorf("telegram file is too big to download")
		return nil, err
	}

	return data, nil
}

// retryDelay is exponential backoff: 1m, 2m, 4m, 8m, ... capped at retryMaxDelay.
func retryDelay(attempts int) (delay time.Duration) {
	delay = retryBaseDelay
	for i := 1; i < attempts; i++ {
		delay *= 2
		if delay >= retryMaxDelay {
			return retryMaxDelay
		}
	}

	return delay
}

func isTextDocument(mimeType string, fileName string) (ok bool) {
	if strings.HasPrefix(mimeType, "text/") {
		return true
	}
	if mimeType == "application/json" || mimeType == "application/xml" {
		return true
	}

	lower := strings.ToLower(fileName)
	for _, ext := range []string{".txt", ".md", ".markdown", ".csv", ".json", ".log"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}

	return false
}

func isImageDocument(mimeType string, fileName string) (ok bool) {
	if strings.HasPrefix(mimeType, "image/") {
		return true
	}

	lower := strings.ToLower(fileName)
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp", ".heic", ".gif", ".bmp"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}

	return false
}

// normalizeTags lowercases, trims and de-duplicates tags, keeping at most 8.
func normalizeTags(tags []string) (normalized []string) {
	seen := make(map[string]bool)
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(tag), "#")))
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		normalized = append(normalized, tag)
		if len(normalized) == 8 {
			break
		}
	}

	return normalized
}

func joinNonEmpty(sep string, parts ...string) (joined string) {
	var nonEmpty []string
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			nonEmpty = append(nonEmpty, part)
		}
	}

	return strings.Join(nonEmpty, sep)
}
