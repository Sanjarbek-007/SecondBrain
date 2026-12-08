package worker

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSplitIntoChunksEmpty(t *testing.T) {
	chunks := splitIntoChunks("   \n  ", 100, 20)
	if len(chunks) != 0 {
		t.Fatalf("expected no chunks, got %d", len(chunks))
	}
}

func TestSplitIntoChunksShortTextIsOneChunk(t *testing.T) {
	chunks := splitIntoChunks("  hello world  ", 100, 20)
	if len(chunks) != 1 || chunks[0] != "hello world" {
		t.Fatalf("unexpected chunks: %q", chunks)
	}
}

func TestSplitIntoChunksRespectsSizeAndCoversText(t *testing.T) {
	sentence := "Kesh qatlami so'rovlarni tezlashtiradi. Кэширование ускоряет запросы. Caching speeds up queries. "
	text := strings.Repeat(sentence, 60)

	chunks := splitIntoChunks(text, 300, 50)
	if len(chunks) < 2 {
		t.Fatalf("expected several chunks, got %d", len(chunks))
	}

	for i, chunk := range chunks {
		if n := utf8.RuneCountInString(chunk); n > 300 {
			t.Errorf("chunk %d has %d runes, more than 300", i, n)
		}
		if !utf8.ValidString(chunk) {
			t.Errorf("chunk %d is not valid UTF-8 (cut inside a Cyrillic letter?)", i)
		}
	}

	// The last words of the text must be in the last chunk.
	if !strings.HasSuffix(chunks[len(chunks)-1], "Caching speeds up queries.") {
		t.Errorf("last chunk does not end the text: %q", chunks[len(chunks)-1])
	}
}

func TestSplitIntoChunksPrefersSentenceBoundary(t *testing.T) {
	text := strings.Repeat("a", 70) + ". " + strings.Repeat("b", 70)
	chunks := splitIntoChunks(text, 100, 10)
	if !strings.HasSuffix(chunks[0], ".") {
		t.Fatalf("first chunk should end at the sentence boundary, got %q", chunks[0])
	}
}

func TestSplitIntoChunksTerminatesWithoutSeparators(t *testing.T) {
	text := strings.Repeat("x", 1000)
	chunks := splitIntoChunks(text, 100, 30)
	if len(chunks) == 0 || len(chunks) > 20 {
		t.Fatalf("unexpected number of chunks: %d", len(chunks))
	}
}

func TestRetryDelay(t *testing.T) {
	cases := map[int]time.Duration{
		1:  time.Minute,
		2:  2 * time.Minute,
		3:  4 * time.Minute,
		4:  8 * time.Minute,
		10: time.Hour,
	}
	for attempts, want := range cases {
		if got := retryDelay(attempts); got != want {
			t.Errorf("retryDelay(%d) = %s, want %s", attempts, got, want)
		}
	}
}

func TestNormalizeTags(t *testing.T) {
	got := normalizeTags([]string{" #Go ", "go", "", "Caching", "#кэш"})
	want := []string{"go", "caching", "кэш"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestIsTextDocument(t *testing.T) {
	if !isTextDocument("text/plain", "") || !isTextDocument("", "Notes.MD") {
		t.Fatal("expected text documents to be detected")
	}
	if isTextDocument("application/pdf", "paper.pdf") {
		t.Fatal("pdf must not be treated as text yet")
	}
}

func TestIsImageDocument(t *testing.T) {
	if !isImageDocument("image/jpeg", "me.jpg") || !isImageDocument("image/png", "") || !isImageDocument("", "Screenshot.PNG") {
		t.Fatal("expected image documents to be detected")
	}
	if isImageDocument("text/plain", "notes.txt") || isImageDocument("application/pdf", "paper.pdf") {
		t.Fatal("non-images must not be treated as images")
	}
}
