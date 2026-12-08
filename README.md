# secondbrain

Telegram bot that saves everything you send (text, links, voice, photos, files).
Step 1 of the project: capture and store. Search and Q&A come next.

## Run

1. Create a bot with @BotFather and copy the token.
2. Start Postgres with pgvector:

       docker compose up -d

3. Set environment variables (see .env.example):

       export TELEGRAM_BOT_TOKEN=...
       export DATABASE_DSN="host=127.0.0.1 user=secondbrain password=secondbrain dbname=secondbrain port=5432 sslmode=disable TimeZone=Asia/Tashkent"

4. Download dependencies and run:

       go mod tidy
       go run ./cmd/bot

## Commands

- /start - help
- /list - last 5 saved items
- /count - number of saved items

## Layout

- cmd/bot - entry point
- internal/config - env config
- internal/model - Item model
- internal/repository - database access (GORM, scope per user)
- internal/service - save/list logic
- internal/bot - Telegram handler (long polling)
