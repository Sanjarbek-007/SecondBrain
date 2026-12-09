package config

import (
	"fmt"
	"os"
)

type Config struct {
	TelegramToken string
	DatabaseDSN   string

	// Embeddings API (deploy/hf-embedder). Optional: when EmbedderURL is empty, chunks are saved without vectors.
	EmbedderURL    string // e.g. https://<user>-<space>.hf.space
	EmbedderAPIKey string // the Space's EMBED_API_KEY secret
	HFToken        string // Hugging Face access token, needed only when the Space is private
}

func Load() (cfg Config, err error) {
	cfg.TelegramToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	if cfg.TelegramToken == "" {
		err = fmt.Errorf("TELEGRAM_BOT_TOKEN is required")
		return cfg, err
	}

	cfg.DatabaseDSN = os.Getenv("DATABASE_DSN")
	if cfg.DatabaseDSN == "" {
		err = fmt.Errorf("DATABASE_DSN is required")
		return cfg, err
	}

	cfg.EmbedderURL = os.Getenv("EMBEDDER_URL")
	cfg.EmbedderAPIKey = os.Getenv("EMBEDDER_API_KEY")
	cfg.HFToken = os.Getenv("HF_TOKEN")
	if cfg.EmbedderURL != "" && cfg.EmbedderAPIKey == "" {
		err = fmt.Errorf("EMBEDDER_API_KEY is required when EMBEDDER_URL is set")
		return cfg, err
	}

	return cfg, nil
}
