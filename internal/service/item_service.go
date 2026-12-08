package service

import (
	"fmt"

	"secondbrain/internal/model"
	"secondbrain/internal/repository"
)

type ItemService struct {
	repo *repository.ItemRepository
}

func NewItemService(repo *repository.ItemRepository) *ItemService {
	return &ItemService{repo: repo}
}

type SaveItemInput struct {
	UserID            int64
	ChatID            int64
	TelegramMessageID int
	Type              string
	Text              string
	URL               string
	FileID            string
	FileUniqueID      string
	FileName          string
	MimeType          string
}

func (s *ItemService) Save(in SaveItemInput) (item *model.Item, err error) {
	if in.UserID == 0 {
		err = fmt.Errorf("user id is required")
		return nil, err
	}
	if in.Type == "" {
		err = fmt.Errorf("item type is required")
		return nil, err
	}
	if in.Text == "" && in.URL == "" && in.FileID == "" {
		err = fmt.Errorf("item is empty")
		return nil, err
	}

	item = &model.Item{
		UserID:            in.UserID,
		ChatID:            in.ChatID,
		TelegramMessageID: in.TelegramMessageID,
		Type:              in.Type,
		Text:              in.Text,
		URL:               in.URL,
		FileID:            in.FileID,
		FileUniqueID:      in.FileUniqueID,
		FileName:          in.FileName,
		MimeType:          in.MimeType,
		Status:            model.ItemStatusPending,
	}

	err = s.repo.Create(item)
	if err != nil {
		return nil, err
	}

	return item, nil
}

func (s *ItemService) Recent(userID int64, limit int) (items []model.Item, err error) {
	items, err = s.repo.ListByUser(userID, limit)
	if err != nil {
		return nil, err
	}

	return items, nil
}

func (s *ItemService) Count(userID int64) (count int64, err error) {
	count, err = s.repo.CountByUser(userID)
	if err != nil {
		return 0, err
	}

	return count, nil
}
