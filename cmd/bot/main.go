package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"secondbrain/internal/bot"
	"secondbrain/internal/config"
	"secondbrain/internal/fetcher"
	"secondbrain/internal/model"
	"secondbrain/internal/provider/spaceai"
	"secondbrain/internal/repository"
	"secondbrain/internal/service"
	"secondbrain/internal/worker"
)

func main() {
	// Stop cleanly on Ctrl+C and on `docker stop` (SIGTERM).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	db, err := gorm.Open(postgres.Open(cfg.DatabaseDSN), &gorm.Config{})
	if err != nil {
		log.Fatalf("database: %v", err)
	}

	err = db.Exec("CREATE EXTENSION IF NOT EXISTS vector").Error
	if err != nil {
		log.Fatalf("enable pgvector: %v", err)
	}

	err = db.AutoMigrate(&model.Item{}, &model.Chunk{})
	if err != nil {
		log.Fatalf("migrate: %v", err)
	}

	// AutoMigrate does not change an existing column's type, so fix the dimension explicitly.
	// It is a no-op when the column is already vector(1024); HNSW needs a fixed dimension.
	err = db.Exec("ALTER TABLE chunks ALTER COLUMN embedding TYPE vector(1024)").Error
	if err != nil {
		log.Fatalf("set embedding dimension: %v", err)
	}

	// HNSW index for cosine-distance search over chunk vectors (bge-m3 vectors are normalized).
	err = db.Exec("CREATE INDEX IF NOT EXISTS chunks_embedding_hnsw_idx ON chunks USING hnsw (embedding vector_cosine_ops)").Error
	if err != nil {
		log.Fatalf("create vector index: %v", err)
	}

	// The library logs failed polls with the full Bot API URL, which contains the token.
	err = tgbotapi.SetLogger(tokenRedactingLogger{token: cfg.TelegramToken})
	if err != nil {
		log.Fatalf("telegram logger: %v", err)
	}

	api, err := tgbotapi.NewBotAPI(cfg.TelegramToken)
	if err != nil {
		// Network errors from the Bot API contain the request URL, which contains the token.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		log.Fatalf("telegram: %v", err)
	}
	log.Printf("bot started as @%s", api.Self.UserName)

	itemRepository := repository.NewItemRepository(db)
	itemService := service.NewItemService(itemRepository)
	handler := bot.NewHandler(api, itemService)

	// All AI runs on our Hugging Face Space (deploy/hf-embedder). Without AI_SPACE_URL every
	// provider stays nil and the worker skips those steps (chunks are still saved, without vectors).
	var providers worker.Providers
	if cfg.AISpaceURL != "" {
		var space *spaceai.Client
		space, err = spaceai.New(cfg.AISpaceURL, cfg.AISpaceAPIKey, cfg.HFToken)
		if err != nil {
			log.Fatalf("ai space: %v", err)
		}
		providers = worker.Providers{Transcriber: space, OCR: space, Summarizer: space, Embedder: space}
	}

	itemWorker := worker.New(itemRepository, fetcher.New(), api, providers)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		itemWorker.Run(ctx)
	}()

	// StopReceivingUpdates closes the updates channel, which makes handler.Run return.
	go func() {
		<-ctx.Done()
		log.Printf("shutting down")
		api.StopReceivingUpdates()
	}()

	handler.Run()
	stop()
	wg.Wait()
}

// tokenRedactingLogger is the telegram-bot-api logger. It replaces the bot token with
// "<token>" before writing, because the library's own log lines include request URLs.
type tokenRedactingLogger struct {
	token string
}

func (l tokenRedactingLogger) Println(v ...interface{}) {
	log.Print(strings.ReplaceAll(fmt.Sprintln(v...), l.token, "<token>"))
}

func (l tokenRedactingLogger) Printf(format string, v ...interface{}) {
	log.Print(strings.ReplaceAll(fmt.Sprintf(format, v...), l.token, "<token>"))
}
