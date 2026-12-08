# Second Brain Bot: handoff for Claude Code

## Who and what

- I'm Sanjarbek, a Go backend developer (microservices, GORM, Gin, repository/service layers). I have a server with a 50GB SSD for deployment.
- Project: a **"second brain" Telegram bot**. Users send anything (text, links, voice messages, screenshots/photos, files) and the bot saves it. Later they ask questions like "what was that article about caching I saw in March?" and the bot answers from their saved material, with sources.
- The idea should work globally, not only for Uzbekistan. Differentiator: effortless capture, auto-summary and tags, time-aware questions ("in March", "last week"), a weekly digest of forgotten items, and good multilingual search (Uzbek, Russian, English).

## Decisions made

- **Interface:** Telegram bot (long polling for now). No separate app for the MVP.
- **Storage:** Telegram cannot be the only storage. Bots cannot read chat history or search by meaning, and users can delete messages. So:
  - Big files (voice, photos, documents) stay in Telegram. We store only `file_id` and `file_unique_id`.
  - Text, metadata, extracted text, summaries and embeddings live in our own **Postgres with pgvector** (one database for everything).
- **Search plan:** hybrid search, embeddings plus BM25, then an LLM answers using only the user's items and shows its sources. Every query is scoped to one user.
- **Privacy:** encrypt data at rest, consider bring-your-own API key, track cost per user from day one.

## Current state (as of 2026-12-08)

- **Step 1 (capture and store): done and tested** with the real bot `@SecondBrainSaveBot`. Text, links, voice, photos sent as files and captions were all saved and processed. Not yet tested: a photo sent as a normal photo (compressed), a `.txt` file (text extraction), and the bot's replies to `/list` and `/count`.
- **Step 2 (processing worker): provider-independent part done.** Link fetching, text documents, chunking, retries and the `chunks` table work. Speech-to-text, OCR, summaries/tags and embeddings are behind interfaces in `internal/provider` and are **skipped until providers are chosen** (`worker.Providers{}` in `main.go` is empty).
- All committed and pushed to `github.com/Sanjarbek-007/SecondBrain` (`main`).
- `go build ./... && go vet ./... && go test ./...` pass.

Layout:

```
cmd/bot/main.go                                entry point: config, DB, CREATE EXTENSION vector, AutoMigrate (items, chunks), bot + worker, graceful shutdown
internal/config/config.go                      TELEGRAM_BOT_TOKEN, DATABASE_DSN (env only, .env is not auto-loaded)
internal/model/item.go                         Item: content, file ids/name/mime, extracted_text, summary, tags (text[]), status, attempts, last_error, next_attempt_at, locked_at
internal/model/chunk.go                        Chunk: item_id, user_id, chunk_index, content, embedding (vector, no fixed dimension yet)
internal/repository/item_repository.go         user-facing queries, always with the ByUser scope
internal/repository/item_worker_repository.go  worker-only, cross-user: ClaimPending (FOR UPDATE SKIP LOCKED), SaveProcessed (tx: replace chunks + update item), MarkRetry, MarkFailed
internal/service/item_service.go               Save (validation), Recent, Count
internal/bot/handler.go                        long polling, /start /list /count, saves text/link/voice/photo/document
internal/provider/provider.go                  Transcriber, OCR, Summarizer, Embedder interfaces (all optional)
internal/fetcher/fetcher.go                    link fetcher with SSRF protection + readability text extraction
internal/worker/worker.go, chunk.go            worker loop, per-type extraction, retries, rune-based chunking
Dockerfile, .dockerignore                      multi-stage build, distroless nonroot runtime
docker-compose.yml                             postgres (pgvector/pgvector:pg19) + bot service
```

Stack: Go 1.25 (`go.mod`; 1.26 locally), `telegram-bot-api/v5`, GORM + `gorm.io/driver/postgres` (pgx), **Postgres 19 with pgvector 1.0.0**, `pgvector-go`, `codeberg.org/readeck/go-readability/v2`, `lib/pq` (for `pq.StringArray` tags).

Item statuses: `pending` (new or waiting for retry) → `processing` (claimed) → `processed` or `failed`.

### How the worker behaves

- Polls every 3s, claims up to 10 items. An item stuck in `processing` for 15 min (crash) is re-claimed. `attempts` is incremented on claim.
- Per type: link → fetch page (title + readable text); voice → transcribe; photo → OCR; document → OCR if image (`image/*` or image extension), read as text if text-like (`.txt`, `.md`, `.csv`, ...), PDFs/Office skipped for now.
- Then: summary + tags (if Summarizer), split into ~1200-rune chunks with ~200 overlap, embeddings (if Embedder), save in one transaction.
- Retries: 1m, 2m, 4m, 8m..., max 5 attempts, then `failed`. Extraction errors that are **permanent** (`fetcher.ErrPermanent`: most 4xx, bad URL, blocked address) or happen on the **last attempt** do not fail the item: it is saved with the user's own text and a note in `last_error`. Summary/embedding errors are always retried.

### Things to keep in mind

- **SSRF:** users send arbitrary URLs. The fetcher checks the resolved IP at dial time and blocks private, loopback, link-local and CGNAT ranges (covers redirects and DNS rebinding). Keep this when changing the fetcher.
- **Bot token leaks:** Telegram file URLs and Bot API URLs contain the token, and Go HTTP errors include the URL. Errors are unwrapped from `*url.Error` before logging or storing in `last_error`. Do the same for any new Telegram call.
- Items processed while a provider was missing are **not** reprocessed automatically when the provider is added; a "reprocess" command is needed then.
- After choosing the embeddings model: change `Chunk.Embedding` to `vector(N)` and add an HNSW index.
- `ItemService.Save` uses plain `if` checks, not `ozzo-validation` yet (convention mismatch, not fixed yet).
- YouTube links only yield the title (page is JavaScript). Later: oEmbed + transcripts.

### Running locally

- `docker compose up -d postgres` (Postgres on `127.0.0.1:5432`), then run the bot with the host Go: export `TELEGRAM_BOT_TOKEN` from `.env` and `DATABASE_DSN="host=127.0.0.1 user=secondbrain password=secondbrain dbname=secondbrain port=5432 sslmode=disable TimeZone=Asia/Tashkent"`, then `go run ./cmd/bot`.
- Full Docker (`docker compose up -d --build`) is written but the bot image has not been built yet (Docker Hub downloads through OrbStack were very slow; restarting OrbStack helped). In Docker the bot gets `DATABASE_DSN` from compose (host `postgres`), only the token from `.env`.
- `.env` must never be committed (it is in `.gitignore` and `.dockerignore`). If it is `source`d, quote the DSN value (it has spaces).

## Coding conventions (please follow)

- Complete, paste-ready code, not partial snippets.
- Flat, explicit implementations. Do not add helper abstractions or shared query-builder layers unless I ask.
- Named return values with `=` assignment, for example `func X() (result T, err error)`.
- Repository/service layering, GORM scope-based filtering, `ozzo-validation` for validation.
- I normally wrap errors with my internal `errcode.EM()`. That package is not in this project, so plain `fmt.Errorf("...: %w", err)` is used for now. Ask me before swapping it in.
- `shopspring/decimal` for any money calculations.

## Next steps (in order)

1. ~~Build and run step 1.~~ Done. Finish the leftover tests: a compressed photo, a `.txt` file, `/list`, `/count`.
2. **Processing worker:** core done (see above). Remaining:
   - choose providers and implement the four interfaces (speech-to-text, OCR, summary/tags LLM, embeddings),
   - fix the embedding dimension + HNSW index, add a reprocess command,
   - PDF text extraction, YouTube oEmbed/transcripts.
3. **Search and Q&A:** hybrid retrieval (pgvector plus Postgres full-text or BM25), date parsing for time-aware questions, LLM answer with sources, as a normal message flow (user asks a question, bot answers).
4. Weekly digest of saved-but-forgotten items.
5. Simple web UI (search box, item list, tags), then test with 5-10 real users.

## Open questions to settle early

- Which providers for embeddings, LLM and speech-to-text (keep them behind small interfaces so they can be swapped)?
- How to separate "save" from "ask" in the chat: a command (`/ask`), automatic detection, or a question mark rule.
- Free-tier limits and cost tracking per user.
- Multilingual embeddings quality for Uzbek and Russian.

## Notes

- My earlier Uzbek RAG system (FastAPI, Anthropic API, BM25) can inform the retrieval design.
- My PII detection and redaction project could become a privacy feature here (scan and redact before sending content to an LLM).
