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
- **Embeddings: BAAI/bge-m3** (1024 dimensions, normalized), self-hosted on my Hugging Face Space and called over HTTP (Spaces only accept plain HTTP from outside, so no gRPC). Chosen because it was the only option with published Uzbek retrieval evidence, it is free, and the text goes to my own Space, not a third-party API.

## Current state (as of 2026-12-10)

- **Step 1 (capture and store): done and tested** with the real bot `@SecondBrainSaveBot`. Text, links, voice, photos sent as files and captions were all saved and processed. `/get <id>` sends a saved item back (photo, voice, document or text); `/list` shows real item IDs. Not yet tested: a photo sent as a normal photo (compressed), a `.txt` file (text extraction), and `/count`.
- **Step 2 (processing worker):** link fetching, text documents, chunking, retries and the `chunks` table work. **Embeddings work end to end** (tested: a new link got a 1024-dim vector with norm 1.0). Speech-to-text, OCR and summaries/tags are still **skipped until providers are chosen**.
- All committed and pushed to `github.com/Sanjarbek-007/SecondBrain` (`main`).
- `go build ./... && go vet ./... && go test ./...` pass.

Layout:

```
cmd/bot/main.go                                entry point: config, DB, CREATE EXTENSION vector, AutoMigrate, ALTER embedding to vector(1024), HNSW index, providers, bot + worker, graceful shutdown
internal/config/config.go                      TELEGRAM_BOT_TOKEN, DATABASE_DSN; optional EMBEDDER_URL, EMBEDDER_API_KEY, HF_TOKEN (env only, .env is not auto-loaded)
internal/model/item.go                         Item: content, file ids/name/mime, extracted_text, summary, tags (text[]), status, attempts, last_error, next_attempt_at, locked_at
internal/model/chunk.go                        Chunk: item_id, user_id, chunk_index, content, embedding vector(1024)
internal/repository/item_repository.go         user-facing queries, always with the ByUser scope (Create, ListByUser, CountByUser, GetByUser)
internal/repository/item_worker_repository.go  worker-only, cross-user: ClaimPending (FOR UPDATE SKIP LOCKED), SaveProcessed (tx: replace chunks + update item), MarkRetry, MarkFailed
internal/service/item_service.go               Save (validation), Recent, Count, Get (ErrItemNotFound)
internal/bot/handler.go                        long polling, /start /list /count /get, saves text/link/voice/photo/document
internal/provider/provider.go                  Transcriber, OCR, Summarizer, Embedder interfaces (all optional)
internal/provider/httpembedder/                Embedder over HTTP to deploy/hf-embedder: batches of 32, 2 min timeout, checks order and 1024 dims
internal/fetcher/fetcher.go                    link fetcher with SSRF protection + readability text extraction
internal/worker/worker.go, chunk.go            worker loop, per-type extraction, retries, rune-based chunking
deploy/hf-embedder/                            the Hugging Face Space: Dockerfile (CPU torch, model baked in at build), app.py (FastAPI + bge-m3), README (sdk: docker)
scripts/run-local.sh                           runs the bot on the host: loads .env, sets the 127.0.0.1 DSN, go run ./cmd/bot
Dockerfile, .dockerignore                      multi-stage build, distroless nonroot runtime
docker-compose.yml                             postgres (pgvector/pgvector:pg19) + bot service
```

Stack: Go 1.25 (`go.mod`; 1.26 locally), `telegram-bot-api/v5`, GORM + `gorm.io/driver/postgres` (pgx), **Postgres 19 with pgvector 1.0.0**, `pgvector-go`, `codeberg.org/readeck/go-readability/v2`, `lib/pq` (for `pq.StringArray` tags). Embedder Space: Python 3.12, torch 2.14.1 (CPU), sentence-transformers 6.3.0, FastAPI, uvicorn.

Item statuses: `pending` (new or waiting for retry) → `processing` (claimed) → `processed` or `failed`.

### How the worker behaves

- Polls every 3s, claims up to 10 items. Each item gets up to 10 min (embedding a long document on the 2-CPU Space is slow); an item stuck in `processing` for 15 min (crash) is re-claimed. `attempts` is incremented on claim.
- Per type: link → fetch page (title + readable text); voice → transcribe; photo → OCR; document → OCR if image (`image/*` or image extension), read as text if text-like (`.txt`, `.md`, `.csv`, ...), PDFs/Office skipped for now.
- Then: summary + tags (if Summarizer), split into ~1200-rune chunks with ~200 overlap, embeddings (if Embedder), save in one transaction.
- Retries: 1m, 2m, 4m, 8m..., max 5 attempts, then `failed`. Extraction errors that are **permanent** (`fetcher.ErrPermanent`: most 4xx, bad URL, blocked address) or happen on the **last attempt** do not fail the item: it is saved with the user's own text and a note in `last_error`. Summary/embedding errors are always retried (a sleeping Space just delays processing).

### Embedder Space (Hugging Face)

- Space `SanjarbekA/my-AI-project`, URL `https://sanjarbeka-my-ai-project.hf.space`. Free "CPU basic" (2 vCPU, 16 GB RAM). It replaced an old Qwen2.5-7B chat demo (too big and slow on this CPU).
- **Public**, so `/embed` requires the `X-Api-Key` header matching the Space secret `EMBED_API_KEY` (same value as `EMBEDDER_API_KEY` in `.env`). The app refuses to start without the secret. `GET /health` needs no key. If the Space is made private, set `HF_TOKEN` in `.env` (sent as `Authorization: Bearer`).
- Free hardware **sleeps after 48 hours** without use; the first request after that waits for wake-up (worker retries cover it).
- To update the Space: edit `deploy/hf-embedder/`, then upload the files on the Space's "Upload files" page (the `hf` CLI is not installed locally). Hugging Face builds the image itself (a local Docker build was very slow through OrbStack).
- Speed: about 5 s for 6 short texts.

### Measured search quality (bge-m3, cosine similarity)

- A Russian or English question scores ~0.53-0.55 against the matching text and ~0.3 against unrelated texts: clear separation.
- An Uzbek question ranks the right text first, but by a small margin (~0.33 vs ~0.29). Uzbek is the weak spot. Planned mitigations for step 3: keyword search next to vectors (hybrid), and having the LLM rewrite an Uzbek question into Russian/English before the vector search.
- Postgres full-text search has `russian` and `english` configurations but no Uzbek one; Uzbek text needs the `simple` configuration (no stemming).

### Things to keep in mind

- **SSRF:** users send arbitrary URLs. The fetcher checks the resolved IP at dial time and blocks private, loopback, link-local and CGNAT ranges (covers redirects and DNS rebinding). Keep this when changing the fetcher.
- **Bot token leaks:** Telegram file URLs and Bot API URLs contain the token, and Go HTTP errors include the URL. Errors are unwrapped from `*url.Error` before logging or storing in `last_error` (`stripURL` in the handler). Do the same for any new Telegram call.
- **Secrets:** never print `.env` values. Secret keys (like `EMBED_API_KEY`) are typed into web forms by me, not by Claude.
- Items processed while a provider was missing are **not** reprocessed automatically: items 1-5 have chunks without vectors. A "reprocess" command is needed.
- GORM `AutoMigrate` does **not** change an existing column's type, so `main.go` runs `ALTER TABLE chunks ALTER COLUMN embedding TYPE vector(1024)` explicitly (a no-op once applied). Switching to a model with another dimension means re-embedding everything.
- `ItemService.Save` uses plain `if` checks, not `ozzo-validation` yet (convention mismatch, not fixed yet).
- YouTube links only yield the title (page is JavaScript), so their vectors carry little meaning. Later: oEmbed + transcripts.

### Running locally

- `docker compose up -d postgres` (Postgres on `127.0.0.1:5432`), then `./scripts/run-local.sh`. It exports every line of `.env` and overrides `DATABASE_DSN` with the `127.0.0.1` one. The log line `worker started: ... embedder=true` confirms the embedder is on.
- `.env` holds `TELEGRAM_BOT_TOKEN`, `DATABASE_DSN`, `EMBEDDER_URL`, `EMBEDDER_API_KEY`. Each must be on its own line (a missing newline once glued two variables together).
- Full Docker (`docker compose up -d --build`) is written but the bot image has not been built yet (Docker Hub downloads through OrbStack were very slow; restarting OrbStack helped). In Docker the bot gets `DATABASE_DSN` from compose (host `postgres`) and the rest from `.env`.
- `.env` must never be committed (it is in `.gitignore` and `.dockerignore`).

## Coding conventions (please follow)

- Complete, paste-ready code, not partial snippets.
- Flat, explicit implementations. Do not add helper abstractions or shared query-builder layers unless I ask.
- Named return values with `=` assignment, for example `func X() (result T, err error)`.
- Repository/service layering, GORM scope-based filtering, `ozzo-validation` for validation.
- I normally wrap errors with my internal `errcode.EM()`. That package is not in this project, so plain `fmt.Errorf("...: %w", err)` is used for now. Ask me before swapping it in.
- `shopspring/decimal` for any money calculations.

## Next steps (in order)

1. Finish the leftover tests: a compressed photo, a `.txt` file, `/count`.
2. **Processing worker:** embeddings done. Remaining:
   - a reprocess command (fills vectors for items 1-5 and anything processed before a provider existed),
   - summary/tags and OCR: proposed Claude Haiku 5.5 (cheap, reads images, so one provider covers both); not decided yet,
   - speech-to-text: undecided. Whisper is unusable for Uzbek. Plan: test ~10 real voice notes (Uzbek, Russian, English, mixed) on ElevenLabs Scribe, Gemini and Aisha STT, then choose,
   - PDF text extraction, YouTube oEmbed/transcripts.
3. **Search and Q&A:** hybrid retrieval (pgvector cosine plus Postgres full-text, `simple` config for Uzbek), Uzbek question rewriting, date parsing for time-aware questions, LLM answer with sources (proposed: Claude Sonnet 5.5), as a normal message flow (user asks a question, bot answers).
4. Weekly digest of saved-but-forgotten items.
5. Simple web UI (search box, item list, tags), then test with 5-10 real users.

## Open questions to settle early

- LLM provider for summaries/OCR/answers (Claude proposed) and speech-to-text provider (test first).
- How to separate "save" from "ask" in the chat: a command (`/ask`), automatic detection, or a question mark rule.
- Free-tier limits and cost tracking per user.
- Whether to keep the embedder on the Hugging Face Space or move it next to Postgres on my own server (needs ~4 GB free RAM; no sleep, text never leaves my server).

## Notes

- My earlier Uzbek RAG system (FastAPI, Anthropic API, BM25) can inform the retrieval design.
- My PII detection and redaction project could become a privacy feature here (scan and redact before sending content to an LLM).
