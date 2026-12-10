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
- **All AI runs on my own Hugging Face Space** (decided 2026-12-10, for the testing phase): no paid APIs, and the text goes only to my Space. Called over plain HTTP (Spaces accept only HTTP from outside, so no gRPC). Quality and speed are limited by the free 2-CPU hardware; paid providers (e.g. Claude) can be revisited before real users.
  - **Embeddings: BAAI/bge-m3** (1024 dimensions, normalized). Chosen because it was the only option with published Uzbek retrieval evidence.
  - **Summaries and tags: Gemma 4 E2B** (`unsloth/gemma-4-E2B-it-GGUF`, `Q4_K_M`, 3.1 GB) through llama-cpp-python, with JSON-schema-constrained output.
  - **Speech-to-text: `Kotib/uzbek_stt_v1`** (Whisper medium fine-tuned for Uzbek, Apache 2.0).
  - **OCR: Tesseract** with `uzb+uzb_cyrl+rus+eng`.

## Current state (as of 2026-12-10)

- **Step 1 (capture and store): done and tested** with the real bot `@SecondBrainSaveBot`. Text, links, voice, photos sent as files and captions were all saved and processed. `/get <id>` sends a saved item back (photo, voice, document or text); `/list` shows real item IDs. Not yet tested: a photo sent as a normal photo (compressed), a `.txt` file (text extraction), and `/count`.
- **Step 2 (processing worker): all four AI steps work end to end** through the Space. Tested: a voice note was transcribed, summarized, tagged and embedded (item 8); OCR read a mixed Uzbek/Russian/English screenshot correctly on the Space; summaries come back in the note's own language. Not yet tested on a real **Uzbek** voice note (the test note was English) or a real screenshot through the bot.
- All committed and pushed to `github.com/Sanjarbek-007/SecondBrain` (`main`, last commit `3ba3e51`).
- `go build ./... && go vet ./... && go test ./...` pass.

Layout:

```
cmd/bot/main.go                                entry point: config, DB, CREATE EXTENSION vector, AutoMigrate, ALTER embedding to vector(1024), HNSW index, token-redacting Telegram logger, providers, bot + worker, graceful shutdown
internal/config/config.go                      TELEGRAM_BOT_TOKEN, DATABASE_DSN; optional AI_SPACE_URL, AI_SPACE_API_KEY, HF_TOKEN (env only, .env is not auto-loaded)
internal/model/item.go                         Item: content, file ids/name/mime, extracted_text, summary, tags (text[]), status, attempts, last_error, next_attempt_at, locked_at
internal/model/chunk.go                        Chunk: item_id, user_id, chunk_index, content, embedding vector(1024)
internal/repository/item_repository.go         user-facing queries, always with the ByUser scope (Create, ListByUser, CountByUser, GetByUser)
internal/repository/item_worker_repository.go  worker-only, cross-user: ClaimPending (FOR UPDATE SKIP LOCKED), SaveProcessed (tx: replace chunks + update item), MarkRetry, MarkFailed
internal/service/item_service.go               Save (validation), Recent, Count, Get (ErrItemNotFound)
internal/bot/handler.go                        long polling, /start /list /count /get, saves text/link/voice/photo/document
internal/provider/provider.go                  Transcriber, OCR, Summarizer, Embedder interfaces (all optional)
internal/provider/spaceai/                     one HTTP client for the Space, implements all four interfaces; embed batches of 32; timeouts: embed 2m, summarize 5m, transcribe 8m, ocr 2m
internal/fetcher/fetcher.go                    link fetcher with SSRF protection + readability text extraction
internal/worker/worker.go, chunk.go            worker loop, per-type extraction, retries, rune-based chunking
deploy/hf-embedder/                            the Hugging Face Space: Dockerfile (ffmpeg, Tesseract packs, CPU torch, llama-cpp-python CPU wheel, all models baked in at build), app.py (FastAPI: /embed /summarize /transcribe /ocr /health), README (sdk: docker)
scripts/run-local.sh                           runs the bot on the host: loads .env, sets the 127.0.0.1 DSN, go run ./cmd/bot
Dockerfile, .dockerignore                      multi-stage build, distroless nonroot runtime
docker-compose.yml                             postgres (pgvector/pgvector:pg19) + bot service
```

Stack: Go 1.25 (`go.mod`; 1.26 locally), `telegram-bot-api/v5`, GORM + `gorm.io/driver/postgres` (pgx), **Postgres 19 with pgvector 1.0.0**, `pgvector-go`, `codeberg.org/readeck/go-readability/v2`, `lib/pq` (for `pq.StringArray` tags). Space: Python 3.12, torch 2.14.1 (CPU), sentence-transformers 6.3.0, transformers, llama-cpp-python 0.3.35 (CPU wheel index `https://abetlen.github.io/llama-cpp-python/whl/cpu`), pytesseract 0.3.13, Pillow 12.3.0, FastAPI 0.162.5, uvicorn 0.54.0.

Item statuses: `pending` (new or waiting for retry) → `processing` (claimed) → `processed` or `failed`.

### How the worker behaves

- Polls every 3s, claims up to 10 items. Each item gets up to 10 min (the 2-CPU Space is slow); an item stuck in `processing` for 15 min (crash) is re-claimed. `attempts` is incremented on claim.
- Per type: link → fetch page (title + readable text); voice → transcribe; photo → OCR; document → OCR if image (`image/*` or image extension), read as text if text-like (`.txt`, `.md`, `.csv`, ...), PDFs/Office skipped for now.
- Then: summary + tags (if Summarizer), split into ~1200-rune chunks with ~200 overlap, embeddings (if Embedder), save in one transaction.
- The save/mark writes get their own 10 s timeout, started **after** processing (a timeout started before it was used up by slow summaries, and results were never saved).
- Retries: 1m, 2m, 4m, 8m..., max 5 attempts, then `failed`. Extraction errors that are **permanent** (`fetcher.ErrPermanent`: most 4xx, bad URL, blocked address) or happen on the **last attempt** do not fail the item: it is saved with the user's own text and a note in `last_error`. Summary/embedding errors are always retried (a sleeping Space just delays processing).

### AI Space (Hugging Face)

- Space `SanjarbekA/my-AI-project`, URL `https://sanjarbeka-my-ai-project.hf.space`. Free "CPU basic" (2 vCPU, 16 GB RAM). ZeroGPU is Gradio-only (not usable with our Docker app); a T4 GPU would cost $0.40/h.
- **Public**, so every `POST` requires the `X-Api-Key` header matching the Space secret `EMBED_API_KEY` (same value as `AI_SPACE_API_KEY` in `.env`). The app refuses to start without the secret. `GET /health` needs no key and lists the loaded models. If the Space is made private, set `HF_TOKEN` in `.env` (sent as `Authorization: Bearer`).
- Endpoints: `/embed {"texts"}`, `/summarize {"text"}` (reads the first 6000 chars), `/transcribe {"audio_base64","mime_type"}` (ffmpeg decodes, cut at 5 min of audio), `/ocr {"image_base64","mime_type"}` (grayscale, upscaled 2x if small). One global lock: one model runs at a time.
- Summaries: the small model drifts into English when the instruction is English, so `app.py` guesses the note's language (Uzbek Latin, Uzbek Cyrillic, Russian, English) and writes the instruction in that language. Tested: each comes back in its own language.
- Speech-to-text is always called with `language="uzbek"`; Kotib still keeps English words as English (useful for mixed notes). On a 6.8 s clip it was the only good option besides `openai/whisper-large-v3-turbo` (4x slower); `navai-uz/whisper-small-uzbek`, `navai-uz/whisper-medium-uzbek` and two wav2vec2 Uzbek models produced garbage.
- Free hardware **sleeps after 48 hours** without use; the first request after that waits for wake-up (worker retries cover it).
- To update the Space: edit `deploy/hf-embedder/`, then upload the files on the Space's "Upload files" page (the `hf` CLI is not installed locally). Hugging Face builds the image itself (a few minutes; a local Docker build was very slow through OrbStack). Poll `/health` until it shows the new model names.
- Speed on the Space: embeddings ~5 s for 6 short texts; summary ~20 s per note; transcription ~2 s per second of audio; OCR ~2 s per image.
- Local testing: a Python venv in the session scratchpad has these packages. The llama-cpp-python macOS arm64 wheel is corrupt upstream, so it was built from source there; ffmpeg and Tesseract are not installed locally (test those on the Space).

### Measured search quality (bge-m3, cosine similarity)

- A Russian or English question scores ~0.53-0.55 against the matching text and ~0.3 against unrelated texts: clear separation.
- An Uzbek question ranks the right text first, but by a small margin (~0.33 vs ~0.29). Uzbek is the weak spot. Planned mitigations for step 3: keyword search next to vectors (hybrid), and having the LLM rewrite an Uzbek question into Russian/English before the vector search.
- Postgres full-text search has `russian` and `english` configurations but no Uzbek one; Uzbek text needs the `simple` configuration (no stemming).

### Things to keep in mind

- **SSRF:** users send arbitrary URLs. The fetcher checks the resolved IP at dial time and blocks private, loopback, link-local and CGNAT ranges (covers redirects and DNS rebinding). Keep this when changing the fetcher.
- **Bot token leaks:** Telegram file URLs and Bot API URLs contain the token, and Go HTTP errors include the URL. Errors are unwrapped from `*url.Error` before logging or storing in `last_error` (`stripURL` in the handler). The telegram-bot-api library also logs failed polls with the full URL, so `main.go` installs `tokenRedactingLogger` via `tgbotapi.SetLogger`. Do the same for any new Telegram call.
- **The bot token was printed in the terminal** before that logger existed (2026-12-10). Revoke it in @BotFather (`/revoke`) and put the new one in `.env` (I do this myself).
- **Secrets:** never print `.env` values. Secret keys (like `EMBED_API_KEY`) are typed into web forms by me, not by Claude.
- Items processed while a provider was missing are **not** reprocessed automatically: items 1-5 have chunks without vectors and no summaries. A "reprocess" command is needed (for now, a manual `UPDATE items SET status='pending', attempts=0 ...` works).
- GORM `AutoMigrate` does **not** change an existing column's type, so `main.go` runs `ALTER TABLE chunks ALTER COLUMN embedding TYPE vector(1024)` explicitly (a no-op once applied). Switching to a model with another dimension means re-embedding everything.
- `ItemService.Save` uses plain `if` checks, not `ozzo-validation` yet (convention mismatch, not fixed yet).
- YouTube links only yield the title (page is JavaScript), so their vectors and summaries carry little meaning. Later: oEmbed + transcripts.

### Running locally

- `docker compose up -d postgres` (Postgres on `127.0.0.1:5432`), then `./scripts/run-local.sh`. It exports every line of `.env` and overrides `DATABASE_DSN` with the `127.0.0.1` one. The log line `worker started: transcriber=true ocr=true summarizer=true embedder=true` confirms the Space is on.
- `.env` holds `TELEGRAM_BOT_TOKEN`, `DATABASE_DSN`, `AI_SPACE_URL`, `AI_SPACE_API_KEY`. Each must be on its own line (a missing newline once glued two variables together).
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

1. Finish the leftover tests: a real Uzbek voice note, a screenshot sent as a photo (compressed), a `.txt` file, `/count`.
2. **Processing worker:** all four AI steps done. Remaining:
   - a reprocess command (fills vectors and summaries for items 1-5 and anything processed before a provider existed),
   - PDF text extraction, YouTube oEmbed/transcripts.
3. **Search and Q&A:** hybrid retrieval (pgvector cosine plus Postgres full-text, `simple` config for Uzbek), Uzbek question rewriting, date parsing for time-aware questions, LLM answer with sources, as a normal message flow (user asks a question, bot answers). Answering on the 2-CPU Space with Gemma 4 E2B will be slow and weak in Uzbek; decide whether to accept that for testing or use a paid model (proposed: Claude Sonnet 5.5).
4. Weekly digest of saved-but-forgotten items.
5. Simple web UI (search box, item list, tags), then test with 5-10 real users.

## Open questions to settle early

- LLM for answering questions: the Space (free, slow) or a paid API.
- How to separate "save" from "ask" in the chat: a command (`/ask`), automatic detection, or a question mark rule.
- Free-tier limits and cost tracking per user.
- Whether to keep the AI on the Hugging Face Space or move it next to Postgres on my own server (needs ~8 GB free RAM for all four models; no sleep, text never leaves my server).

## Notes

- My earlier Uzbek RAG system (FastAPI, Anthropic API, BM25) can inform the retrieval design.
- My PII detection and redaction project could become a privacy feature here (scan and redact before sending content to an LLM).
