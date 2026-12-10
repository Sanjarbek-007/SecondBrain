// Package spaceai calls our own AI API (deploy/hf-embedder, running on a Hugging Face Space)
// and implements all four provider interfaces with it:
// embeddings (bge-m3), summaries and tags (Gemma 4 E2B), speech-to-text (Uzbek Whisper) and OCR (Tesseract).
package spaceai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"secondbrain/internal/provider"
)

const (
	// Dimension is the vector size of BAAI/bge-m3. model.Chunk.Embedding is vector(1024) to match.
	Dimension = 1024

	embedBatchSize = 32 // texts per request; the server accepts at most 64

	// The Space runs on 2 CPUs and handles one request at a time, and a sleeping Space
	// needs time to wake up, so the timeouts are generous. All stay below the worker's item timeout.
	embedTimeout      = 2 * time.Minute
	summarizeTimeout  = 5 * time.Minute
	transcribeTimeout = 8 * time.Minute
	ocrTimeout        = 2 * time.Minute

	maxResponseBytes = 32 << 20 // 32 vectors as JSON is about 1 MB; this is a safety cap
	maxErrorBodyRead = 512      // bytes of an error response kept for the error message
)

var (
	_ provider.Embedder    = (*Client)(nil)
	_ provider.Summarizer  = (*Client)(nil)
	_ provider.Transcriber = (*Client)(nil)
	_ provider.OCR         = (*Client)(nil)
)

type Client struct {
	baseURL string
	apiKey  string
	hfToken string
	http    *http.Client
}

// New creates the client. baseURL is the Space URL, e.g. https://<user>-<space>.hf.space.
// apiKey is the Space's EMBED_API_KEY secret. hfToken is needed only when the Space is private.
func New(baseURL, apiKey, hfToken string) (c *Client, err error) {
	parsed, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil {
		err = fmt.Errorf("parse ai space url: %w", err)
		return nil, err
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		err = fmt.Errorf("ai space url must start with http:// or https://")
		return nil, err
	}
	if apiKey == "" {
		err = fmt.Errorf("ai space api key is required")
		return nil, err
	}

	c = &Client{
		baseURL: parsed.String(),
		apiKey:  apiKey,
		hfToken: hfToken,
		http:    &http.Client{}, // timeouts are set per request, they differ per endpoint
	}

	return c, nil
}

type embedRequest struct {
	Texts []string `json:"texts"`
}

type embedResponse struct {
	Model      string      `json:"model"`
	Dim        int         `json:"dim"`
	Embeddings [][]float32 `json:"embeddings"`
}

// Embed returns one 1024-dimension vector per text, in the same order.
// Texts are sent in batches so one long document does not become one huge request.
func (c *Client) Embed(ctx context.Context, texts []string) (vectors [][]float32, err error) {
	vectors = make([][]float32, 0, len(texts))

	for start := 0; start < len(texts); start += embedBatchSize {
		end := min(start+embedBatchSize, len(texts))
		batch := texts[start:end]

		var result embedResponse
		err = c.post(ctx, "/embed", embedTimeout, embedRequest{Texts: batch}, &result)
		if err != nil {
			err = fmt.Errorf("embed texts %d-%d: %w", start, end-1, err)
			return nil, err
		}

		if len(result.Embeddings) != len(batch) {
			err = fmt.Errorf("embed texts %d-%d: got %d vectors for %d texts", start, end-1, len(result.Embeddings), len(batch))
			return nil, err
		}
		for i, vector := range result.Embeddings {
			if len(vector) != Dimension {
				err = fmt.Errorf("embed: vector %d has %d dimensions, want %d (model %q)", start+i, len(vector), Dimension, result.Model)
				return nil, err
			}
		}

		vectors = append(vectors, result.Embeddings...)
	}

	return vectors, nil
}

type summarizeRequest struct {
	Text string `json:"text"`
}

type summarizeResponse struct {
	Summary string   `json:"summary"`
	Tags    []string `json:"tags"`
}

// Summarize returns a 1-2 sentence summary and a few tags, in the language of the text.
// The server only reads the first 6000 characters.
func (c *Client) Summarize(ctx context.Context, text string) (result provider.Summary, err error) {
	var response summarizeResponse
	err = c.post(ctx, "/summarize", summarizeTimeout, summarizeRequest{Text: text}, &response)
	if err != nil {
		err = fmt.Errorf("summarize: %w", err)
		return result, err
	}

	result.Summary = response.Summary
	result.Tags = response.Tags

	return result, nil
}

type transcribeRequest struct {
	AudioBase64 string `json:"audio_base64"`
	MimeType    string `json:"mime_type"`
}

type ocrRequest struct {
	ImageBase64 string `json:"image_base64"`
	MimeType    string `json:"mime_type"`
}

type textResponse struct {
	Text string `json:"text"`
}

// Transcribe turns a voice message (any format ffmpeg reads; Telegram sends OGG/Opus) into text.
// The model is tuned for Uzbek; the server stops after 5 minutes of audio.
func (c *Client) Transcribe(ctx context.Context, audio []byte, mimeType string) (text string, err error) {
	request := transcribeRequest{AudioBase64: base64.StdEncoding.EncodeToString(audio), MimeType: mimeType}

	var response textResponse
	err = c.post(ctx, "/transcribe", transcribeTimeout, request, &response)
	if err != nil {
		err = fmt.Errorf("transcribe: %w", err)
		return "", err
	}

	return response.Text, nil
}

// ExtractText reads the text in an image with Tesseract (Uzbek Latin and Cyrillic, Russian, English).
func (c *Client) ExtractText(ctx context.Context, image []byte, mimeType string) (text string, err error) {
	request := ocrRequest{ImageBase64: base64.StdEncoding.EncodeToString(image), MimeType: mimeType}

	var response textResponse
	err = c.post(ctx, "/ocr", ocrTimeout, request, &response)
	if err != nil {
		err = fmt.Errorf("ocr: %w", err)
		return "", err
	}

	return response.Text, nil
}

// post sends request as JSON to path and decodes the JSON answer into response.
func (c *Client) post(ctx context.Context, path string, timeout time.Duration, request any, response any) (err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, err := json.Marshal(request)
	if err != nil {
		err = fmt.Errorf("encode request: %w", err)
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		err = fmt.Errorf("build request: %w", err)
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", c.apiKey)
	if c.hfToken != "" {
		// Hugging Face checks this token before the request reaches a private Space.
		req.Header.Set("Authorization", "Bearer "+c.hfToken)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// The URL holds no secrets (keys are in headers), but keep errors short and uniform.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		err = fmt.Errorf("call ai space: %w", err)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// A sleeping or rebuilding Space answers with 503 and an HTML page; keep only the start.
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyRead))
		err = fmt.Errorf("ai space returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
		return err
	}

	err = json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(response)
	if err != nil {
		err = fmt.Errorf("decode response: %w", err)
		return err
	}

	return nil
}
