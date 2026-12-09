package httpembedder

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeServer answers like deploy/hf-embedder: vector i starts with the length of text i,
// so the test can check that order is kept across batches.
func fakeServer(t *testing.T, requests *int) (server *httptest.Server) {
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requests++
		if r.URL.Path != "/embed" || r.Header.Get("X-Api-Key") != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "Bearer hf_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		var req embedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(req.Texts) > batchSize {
			t.Errorf("batch of %d texts, want at most %d", len(req.Texts), batchSize)
		}

		resp := embedResponse{Model: "test", Dim: Dimension}
		for _, text := range req.Texts {
			vector := make([]float32, Dimension)
			vector[0] = float32(len(text))
			resp.Embeddings = append(resp.Embeddings, vector)
		}
		json.NewEncoder(w).Encode(resp)
	}))

	return server
}

func TestEmbedBatchesAndKeepsOrder(t *testing.T) {
	requests := 0
	server := fakeServer(t, &requests)
	defer server.Close()

	e, err := New(server.URL+"/", "secret", "hf_test")
	if err != nil {
		t.Fatal(err)
	}

	texts := make([]string, 70)
	for i := range texts {
		texts[i] = strings.Repeat("a", i+1)
	}

	vectors, err := e.Embed(context.Background(), texts)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if requests != 3 {
		t.Errorf("requests = %d, want 3 (32 + 32 + 6)", requests)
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

func TestEmbedReportsServerErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("<html>Space is sleeping</html>"))
	}))
	defer server.Close()

	e, err := New(server.URL, "secret", "")
	if err != nil {
		t.Fatal(err)
	}

	_, err = e.Embed(context.Background(), []string{"hello"})
	if err == nil || !strings.Contains(err.Error(), "status 503") {
		t.Fatalf("expected a 503 error, got %v", err)
	}
}

func TestEmbedRejectsWrongDimension(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(embedResponse{Model: "other", Dim: 3, Embeddings: [][]float32{{1, 2, 3}}})
	}))
	defer server.Close()

	e, err := New(server.URL, "secret", "")
	if err != nil {
		t.Fatal(err)
	}

	_, err = e.Embed(context.Background(), []string{"hello"})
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
