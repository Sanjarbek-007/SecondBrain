package spaceai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeSpace answers like deploy/hf-embedder. For /embed, vector i starts with the length of text i,
// so the test can check that order is kept across batches.
func fakeSpace(t *testing.T, requests map[string]int) (server *httptest.Server) {
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests[r.URL.Path]++
		if r.Header.Get("X-Api-Key") != "secret" || r.Header.Get("Authorization") != "Bearer hf_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/embed":
			var req embedRequest
			json.NewDecoder(r.Body).Decode(&req)
			if len(req.Texts) > embedBatchSize {
				t.Errorf("batch of %d texts, want at most %d", len(req.Texts), embedBatchSize)
			}
			resp := embedResponse{Model: "test", Dim: Dimension}
			for _, text := range req.Texts {
				vector := make([]float32, Dimension)
				vector[0] = float32(len(text))
				resp.Embeddings = append(resp.Embeddings, vector)
			}
			json.NewEncoder(w).Encode(resp)

		case "/summarize":
			var req summarizeRequest
			json.NewDecoder(r.Body).Decode(&req)
			json.NewEncoder(w).Encode(summarizeResponse{Summary: "about " + req.Text, Tags: []string{"kesh", "redis"}})

		case "/transcribe":
			var req transcribeRequest
			json.NewDecoder(r.Body).Decode(&req)
			audio, _ := base64.StdEncoding.DecodeString(req.AudioBase64)
			json.NewEncoder(w).Encode(textResponse{Text: "heard " + string(audio) + " as " + req.MimeType})

		case "/ocr":
			var req ocrRequest
			json.NewDecoder(r.Body).Decode(&req)
			image, _ := base64.StdEncoding.DecodeString(req.ImageBase64)
			json.NewEncoder(w).Encode(textResponse{Text: "read " + string(image)})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	return server
}

func newTestClient(t *testing.T, url string) (c *Client) {
	c, err := New(url+"/", "secret", "hf_test")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEmbedBatchesAndKeepsOrder(t *testing.T) {
	requests := map[string]int{}
	server := fakeSpace(t, requests)
	defer server.Close()

	texts := make([]string, 70)
	for i := range texts {
		texts[i] = strings.Repeat("a", i+1)
	}

	vectors, err := newTestClient(t, server.URL).Embed(context.Background(), texts)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if requests["/embed"] != 3 {
		t.Errorf("requests = %d, want 3 (32 + 32 + 6)", requests["/embed"])
	}
	if len(vectors) != len(texts) {
		t.Fatalf("got %d vectors for %d texts", len(vectors), len(texts))
	}
	for i, vector := range vectors {
		if int(vector[0]) != i+1 {
			t.Fatalf("vector %d belongs to text of length %d: order lost", i, int(vector[0]))
		}
	}
}

func TestSummarizeTranscribeOCR(t *testing.T) {
	server := fakeSpace(t, map[string]int{})
	defer server.Close()
	c := newTestClient(t, server.URL)
	ctx := context.Background()

	summary, err := c.Summarize(ctx, "redis")
	if err != nil || summary.Summary != "about redis" || len(summary.Tags) != 2 {
		t.Errorf("summarize: %+v, %v", summary, err)
	}

	text, err := c.Transcribe(ctx, []byte("voice"), "audio/ogg")
	if err != nil || text != "heard voice as audio/ogg" {
		t.Errorf("transcribe: %q, %v", text, err)
	}

	text, err = c.ExtractText(ctx, []byte("screenshot"), "image/png")
	if err != nil || text != "read screenshot" {
		t.Errorf("ocr: %q, %v", text, err)
	}
}

func TestReportsServerErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("<html>Space is sleeping</html>"))
	}))
	defer server.Close()

	c, err := New(server.URL, "secret", "")
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.Embed(context.Background(), []string{"hello"})
	if err == nil || !strings.Contains(err.Error(), "status 503") {
		t.Fatalf("expected a 503 error, got %v", err)
	}
	_, err = c.Summarize(context.Background(), "hello")
	if err == nil || !strings.Contains(err.Error(), "status 503") {
		t.Fatalf("expected a 503 error, got %v", err)
	}
}

func TestEmbedRejectsWrongDimension(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(embedResponse{Model: "other", Dim: 3, Embeddings: [][]float32{{1, 2, 3}}})
	}))
	defer server.Close()

	c, err := New(server.URL, "secret", "")
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.Embed(context.Background(), []string{"hello"})
	if err == nil || !strings.Contains(err.Error(), "dimensions") {
		t.Fatalf("expected a dimension error, got %v", err)
	}
}

func TestNewValidates(t *testing.T) {
	if _, err := New("ftp://example.com", "secret", ""); err == nil {
		t.Error("ftp url must be rejected")
	}
	if _, err := New("https://example.hf.space", "", ""); err == nil {
		t.Error("missing api key must be rejected")
	}
}
