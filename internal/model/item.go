package model

import (
	"time"

	"github.com/lib/pq"
)

const (
	ItemTypeText     = "text"
	ItemTypeLink     = "link"
	ItemTypeVoice    = "voice"
	ItemTypePhoto    = "photo"
	ItemTypeDocument = "document"

	ItemStatusPending    = "pending"    // waiting for the worker (new, or waiting for a retry)
	ItemStatusProcessing = "processing" // claimed by the worker right now
	ItemStatusProcessed  = "processed"
	ItemStatusFailed     = "failed" // gave up after max attempts
)

// Item is one thing a user sent to the bot.
// Big files stay in Telegram, we keep only FileID.
// Extracted text, summary, tags and chunks are filled in later by the worker.
type Item struct {
	ID                uint           `gorm:"primaryKey"`
	UserID            int64          `gorm:"index;not null"` // telegram user id
	ChatID            int64          `gorm:"not null"`
	TelegramMessageID int            `gorm:"not null"`
	Type              string         `gorm:"size:20;index;not null"`
	Text              string         `gorm:"type:text"` // original text or caption
	URL               string         `gorm:"type:text"`
	FileID            string         `gorm:"size:255"`
	FileUniqueID      string         `gorm:"size:255"`
	FileName          string         `gorm:"size:255"`  // documents only
	MimeType          string         `gorm:"size:100"`  // voice and documents
	ExtractedText     string         `gorm:"type:text"` // page text, transcript, OCR
	Summary           string         `gorm:"type:text"`
	Tags              pq.StringArray `gorm:"type:text[]"`
	Status            string         `gorm:"size:20;index;not null;default:pending"`
	Attempts          int            `gorm:"not null;default:0"` // incremented every time the worker claims the item
	LastError         string         `gorm:"type:text"`
	NextAttemptAt     *time.Time     `gorm:"index"` // pending items are not claimed before this time
	LockedAt          *time.Time     // when the worker claimed it; used to recover items after a crash
	ProcessedAt       *time.Time
	CreatedAt         time.Time `gorm:"index"`
	UpdatedAt         time.Time
}

func (Item) TableName() string {
	return "items"
}
