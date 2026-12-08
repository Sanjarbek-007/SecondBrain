package config

import (
	"fmt"
	"os"
)

type Config struct {
	TelegramToken string
	DatabaseDSN   string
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

	return cfg, nil
}
