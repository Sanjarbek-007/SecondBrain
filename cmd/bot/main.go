package main

import (
	"context"
	"errors"
	"log"
	"net/url"
	"os/signal"
	"sync"
	"syscall"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"secondbrain/internal/bot"
	"secondbrain/internal/config"
	"secondbrain/internal/fetcher"
	"secondbrain/internal/model"
	"secondbrain/internal/provider/httpembedder"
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

	// Providers left nil are skipped by the worker. Transcription, OCR and summaries are not chosen yet.
	var providers worker.Providers
	if cfg.EmbedderURL != "" {
		var embedder *httpembedder.Embedder
		embedder, err = httpembedder.New(cfg.EmbedderURL, cfg.EmbedderAPIKey, cfg.HFToken)
		if err != nil {
			log.Fatalf("embedder: %v", err)
		}
		providers.Embedder = embedder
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
