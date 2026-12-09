package model

import (
	"time"

	"github.com/pgvector/pgvector-go"
)

// Chunk is a piece of an item's text, the unit we search over.
// UserID is copied from the item so search can filter by user without a join.
//
// Embedding is 1024-dimensional to match BAAI/bge-m3 (httpembedder.Dimension).
// Vectors are normalized, so search uses cosine distance with the HNSW index created in main.go.
// Changing the model to one with another dimension means re-embedding every chunk.
type Chunk struct {
	ID         uint             `gorm:"primaryKey"`
	ItemID     uint             `gorm:"index;not null"`
	UserID     int64            `gorm:"index;not null"`
	ChunkIndex int              `gorm:"not null"` // position inside the item, starting at 0
	Content    string           `gorm:"type:text;not null"`
	Embedding  *pgvector.Vector `gorm:"type:vector(1024)"` // nil when no embeddings provider is configured
	CreatedAt  time.Time
}

func (Chunk) TableName() string {
	return "chunks"
}
