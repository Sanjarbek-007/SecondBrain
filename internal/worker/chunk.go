package worker

import "strings"

const (
	chunkSizeRunes    = 1200 // ~300 tokens: small enough for precise search, big enough for context
	chunkOverlapRunes = 200  // repeat the end of a chunk at the start of the next so sentences are not cut off
)

// chunk break points, best first: paragraph, line, sentence, word.
var chunkSeparators = []string{"\n\n", "\n", ". ", "? ", "! ", " "}

// splitIntoChunks cuts text into pieces of at most size runes that overlap by about overlap runes.
// It counts runes, not bytes, so Uzbek and Russian (Cyrillic) text is measured correctly.
// It prefers to cut at a paragraph, line, sentence or word boundary in the second half of a chunk.
func splitIntoChunks(text string, size int, overlap int) (chunks []string) {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) == 0 {
		return nil
	}

	start := 0
	for start < len(runes) {
		end := start + size
		if end >= len(runes) {
			last := strings.TrimSpace(string(runes[start:]))
			if last != "" {
				chunks = append(chunks, last)
			}
			break
		}

		cut := findChunkBreak(runes, start+size/2, end)
		piece := strings.TrimSpace(string(runes[start:cut]))
		if piece != "" {
			chunks = append(chunks, piece)
		}

		next := cut - overlap
		// Start the overlap at a word boundary, not in the middle of a word.
		for next < cut && next > 0 && runes[next-1] != ' ' && runes[next-1] != '\n' {
			next++
		}
		if next <= start {
			next = cut
		}
		start = next
	}

	return chunks
}

// findChunkBreak returns the position right after the best separator in runes[min:end],
// searching from the end, or end if there is none.
func findChunkBreak(runes []rune, min int, end int) (pos int) {
	for _, sep := range chunkSeparators {
		sepRunes := []rune(sep)
		for i := end; i-len(sepRunes) >= min; i-- {
			if string(runes[i-len(sepRunes):i]) == sep {
				return i
			}
		}
	}

	return end
}
