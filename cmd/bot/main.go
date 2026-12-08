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

	// No AI providers are configured yet: the worker fetches link pages, reads text documents
	// and creates chunks; transcription, OCR, summaries and embeddings are skipped.
	itemWorker := worker.New(itemRepository, fetcher.New(), api, worker.Providers{})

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
