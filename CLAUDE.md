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

## Current state (step 1 compiles, not yet run end to end)

`go mod tidy && go build ./... && go vet ./...` pass (Go 1.26 locally; tidy bumped the `go` directive to 1.25.0 because pgx v5.10 requires it). Not yet run against a real bot token and Postgres.

Layout:

```
cmd/bot/main.go                        entry point: config, GORM/Postgres, CREATE EXTENSION vector, AutoMigrate, bot
internal/config/config.go              TELEGRAM_BOT_TOKEN, DATABASE_DSN
internal/model/item.go                 Item model (type, text, url, file ids, extracted_text, summary, status)
internal/repository/item_repository.go Create, ListByUser, CountByUser, ByUser scope
internal/service/item_service.go       Save (validation), Recent, Count
internal/bot/handler.go                long polling, /start /list /count, saves text/link/voice/photo/document
docker-compose.yml                     pgvector/pgvector:pg16 on 127.0.0.1:5432
.env.example
README.md
```

Stack: Go 1.24, `github.com/go-telegram-bot-api/telegram-bot-api/v5`, GORM with `gorm.io/driver/postgres`, Postgres 16 with pgvector.

Item statuses: `pending` (just saved), `processed`, `failed`. New items start as `pending`, and a worker will pick them up in step 2.

## Coding conventions (please follow)

- Complete, paste-ready code, not partial snippets.
- Flat, explicit implementations. Do not add helper abstractions or shared query-builder layers unless I ask.
- Named return values with `=` assignment, for example `func X() (result T, err error)`.
- Repository/service layering, GORM scope-based filtering, `ozzo-validation` for validation.
- I normally wrap errors with my internal `errcode.EM()`. That package is not in this project, so plain `fmt.Errorf("...: %w", err)` is used for now. Ask me before swapping it in.
- `shopspring/decimal` for any money calculations.

## Next steps (in order)

1. Build and run step 1. Create a bot with @BotFather, `docker compose up -d`, set env vars, `go run ./cmd/bot`. Confirm that text, links, voice, photos and files are saved and that `/list` and `/count` work.
2. **Processing worker** that picks up `pending` items:
   - fetch and clean web pages for links,
   - transcribe voice messages (speech-to-text API),
   - OCR for screenshots/photos,
   - generate summary and tags,
   - split into chunks and create embeddings (add pgvector column or a separate `chunks` table),
   - set status to `processed` or `failed` with retry.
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
