// Package httpembedder implements provider.Embedder by calling our own embedding API
// (deploy/hf-embedder: BAAI/bge-m3 behind FastAPI), hosted on a Hugging Face Space
// or any other server.
package httpembedder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// Dimension is the vector size of BAAI/bge-m3. model.Chunk.Embedding is vector(1024) to match.
	Dimension = 1024

	batchSize        = 32              // texts per request; the server accepts at most 64
	requestTimeout   = 2 * time.Minute // a sleeping Space needs time to wake up and load the model
	maxResponseBytes = 32 << 20        // 32 texts * 1024 floats as JSON is about 1 MB; this is a safety cap
	maxErrorBodyRead = 512             // bytes of an error response kept for the error message
)

type Embedder struct {
	embedURL string
	apiKey   string
	hfToken  string
	client   *http.Client
}

// New creates the client. baseURL is the Space URL, e.g. https://<user>-<space>.hf.space.
// apiKey is the Space's EMBED_API_KEY secret. hfToken is needed only when the Space is private.
func New(baseURL, apiKey, hfToken string) (e *Embedder, err error) {
	parsed, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil {
		err = fmt.Errorf("parse embedder url: %w", err)
		return nil, err
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		err = fmt.Errorf("embedder url must start with http:// or https://")
		return nil, err
	}
	if apiKey == "" {
		err = fmt.Errorf("embedder api key is required")
		return nil, err
	}

	e = &Embedder{
		embedURL: parsed.String() + "/embed",
		apiKey:   apiKey,
		hfToken:  hfToken,
		client:   &http.Client{Timeout: requestTimeout},
	}

	return e, nil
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
func (e *Embedder) Embed(ctx context.Context, texts []string) (vectors [][]float32, err error) {
	vectors = make([][]float32, 0, len(texts))

	for start := 0; start < len(texts); start += batchSize {
		end := min(start+batchSize, len(texts))

		var batch [][]float32
		batch, err = e.embedBatch(ctx, texts[start:end])
		if err != nil {
			err = fmt.Errorf("embed texts %d-%d: %w", start, end-1, err)
			return nil, err
		}
		vectors = append(vectors, batch...)
	}

	return vectors, nil
}

func (e *Embedder) embedBatch(ctx context.Context, texts []string) (vectors [][]float32, err error) {
	body, err := json.Marshal(embedRequest{Texts: texts})
	if err != nil {
		err = fmt.Errorf("encode request: %w", err)
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.embedURL, bytes.NewReader(body))
	if err != nil {
		err = fmt.Errorf("build request: %w", err)
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", e.apiKey)
	if e.hfToken != "" {
		// Hugging Face checks this token before the request reaches a private Space.
		req.Header.Set("Authorization", "Bearer "+e.hfToken)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		// The URL holds no secrets (keys are in headers), but keep errors short and uniform.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		err = fmt.Errorf("call embedder: %w", err)
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// A sleeping or rebuilding Space answers with 503 and an HTML page; keep only the start.
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyRead))
		err = fmt.Errorf("embedder returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
		return nil, err
	}

	var result embedResponse
	err = json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&result)
	if err != nil {
		err = fmt.Errorf("decode response: %w", err)
		return nil, err
	}

	if len(result.Embeddings) != len(texts) {
		err = fmt.Errorf("got %d vectors for %d texts", len(result.Embeddings), len(texts))
		return nil, err
	}
	for i, vector := range result.Embeddings {
		if len(vector) != Dimension {
			err = fmt.Errorf("vector %d has %d dimensions, want %d (model %q)", i, len(vector), Dimension, result.Model)
			return nil, err
		}
	}

	return result.Embeddings, nil
}
