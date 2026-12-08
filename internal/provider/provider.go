// Package provider holds the small interfaces for external AI services.
// Each one is optional: when it is nil the worker skips that step,
// so the bot keeps working before providers are chosen and when one is down for good.
package provider

import "context"

// Transcriber turns a voice message into text (speech-to-text).
type Transcriber interface {
	Transcribe(ctx context.Context, audio []byte, mimeType string) (text string, err error)
}

// OCR reads text from an image (screenshots, photos of notes).
type OCR interface {
	ExtractText(ctx context.Context, image []byte, mimeType string) (text string, err error)
}

// Summarizer writes a short summary and a few tags for an item's text.
type Summarizer interface {
	Summarize(ctx context.Context, text string) (result Summary, err error)
}

type Summary struct {
	Summary string
	Tags    []string
}

// Embedder turns texts into vectors for semantic search.
// It must return exactly one vector per input text, in the same order.
type Embedder interface {
	Embed(ctx context.Context, texts []string) (vectors [][]float32, err error)
}
