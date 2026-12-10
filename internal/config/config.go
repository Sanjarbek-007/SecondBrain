package config

import (
	"fmt"
	"os"
)

type Config struct {
	TelegramToken string
	DatabaseDSN   string

	// Our AI API on a Hugging Face Space (deploy/hf-embedder): embeddings, summaries, speech-to-text, OCR.
	// Optional: when AISpaceURL is empty, those steps are skipped and chunks are saved without vectors.
	AISpaceURL    string // e.g. https://<user>-<space>.hf.space
	AISpaceAPIKey string // the Space's EMBED_API_KEY secret
	HFToken       string // Hugging Face access token, needed only when the Space is private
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

	cfg.AISpaceURL = os.Getenv("AI_SPACE_URL")
	cfg.AISpaceAPIKey = os.Getenv("AI_SPACE_API_KEY")
	cfg.HFToken = os.Getenv("HF_TOKEN")
	if cfg.AISpaceURL != "" && cfg.AISpaceAPIKey == "" {
		err = fmt.Errorf("AI_SPACE_API_KEY is required when AI_SPACE_URL is set")
		return cfg, err
	}

	return cfg, nil
}
