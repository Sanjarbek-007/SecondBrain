package model

import (
	"time"

	"github.com/pgvector/pgvector-go"
)

// Chunk is a piece of an item's text, the unit we search over.
// UserID is copied from the item so search can filter by user without a join.
//
// Embedding has no fixed dimension yet because the embeddings provider is not chosen.
// Once it is, change the type to vector(N) and add an HNSW index.
type Chunk struct {
	ID         uint             `gorm:"primaryKey"`
	ItemID     uint             `gorm:"index;not null"`
	UserID     int64            `gorm:"index;not null"`
	ChunkIndex int              `gorm:"not null"` // position inside the item, starting at 0
	Content    string           `gorm:"type:text;not null"`
	Embedding  *pgvector.Vector `gorm:"type:vector"` // nil until an embeddings provider is configured
	CreatedAt  time.Time
}

func (Chunk) TableName() string {
	return "chunks"
}
