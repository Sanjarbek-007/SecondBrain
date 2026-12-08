package bot

import (
	"fmt"
	"log"
	"regexp"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"secondbrain/internal/model"
	"secondbrain/internal/service"
)

var urlRegexp = regexp.MustCompile(`https?://[^\s]+`)

type Handler struct {
	api     *tgbotapi.BotAPI
	service *service.ItemService
}

func NewHandler(api *tgbotapi.BotAPI, itemService *service.ItemService) *Handler {
	return &Handler{api: api, service: itemService}
}

// Run starts long polling and blocks forever.
func (h *Handler) Run() {
	updateConfig := tgbotapi.NewUpdate(0)
	updateConfig.Timeout = 30

	updates := h.api.GetUpdatesChan(updateConfig)
	for update := range updates {
		if update.Message == nil {
			continue
		}

		h.handleMessage(update.Message)
	}
}

func (h *Handler) handleMessage(msg *tgbotapi.Message) {
	if msg.From == nil {
		return
	}

	if msg.IsCommand() {
		h.handleCommand(msg)
		return
	}

	in := service.SaveItemInput{
		UserID:            msg.From.ID,
		ChatID:            msg.Chat.ID,
		TelegramMessageID: msg.MessageID,
	}

	switch {
	case msg.Voice != nil:
		in.Type = model.ItemTypeVoice
		in.FileID = msg.Voice.FileID
		in.FileUniqueID = msg.Voice.FileUniqueID
		in.MimeType = msg.Voice.MimeType
		in.Text = msg.Caption

	case len(msg.Photo) > 0:
		// Telegram sends several sizes, the last one is the biggest.
		photo := msg.Photo[len(msg.Photo)-1]
		in.Type = model.ItemTypePhoto
		in.FileID = photo.FileID
		in.FileUniqueID = photo.FileUniqueID
		in.Text = msg.Caption

	case msg.Document != nil:
		in.Type = model.ItemTypeDocument
		in.FileID = msg.Document.FileID
		in.FileUniqueID = msg.Document.FileUniqueID
		in.FileName = msg.Document.FileName
		in.MimeType = msg.Document.MimeType
		in.Text = msg.Caption

	case msg.Text != "":
		in.Text = msg.Text
		in.Type = model.ItemTypeText

		foundURL := urlRegexp.FindString(msg.Text)
		for _, entity := range msg.Entities {
			if entity.Type == "text_link" && entity.URL != "" {
				foundURL = entity.URL
				break
			}
		}
		if foundURL != "" {
			in.Type = model.ItemTypeLink
			in.URL = foundURL
		}

	default:
		h.reply(msg.Chat.ID, msg.MessageID, "I can save text, links, voice messages, photos and files.")
		return
	}

	_, err := h.service.Save(in)
	if err != nil {
		log.Printf("save item failed: user=%d err=%v", msg.From.ID, err)
		h.reply(msg.Chat.ID, msg.MessageID, "Could not save this, please try again.")
		return
	}

	h.reply(msg.Chat.ID, msg.MessageID, "Saved ✅")
}

func (h *Handler) handleCommand(msg *tgbotapi.Message) {
	switch msg.Command() {
	case "start":
		h.reply(msg.Chat.ID, 0, "Send me anything you want to remember: text, links, voice messages, photos or files.\n\n/list - last 5 saved items\n/count - how many items you saved")

	case "count":
		count, err := h.service.Count(msg.From.ID)
		if err != nil {
			log.Printf("count items failed: user=%d err=%v", msg.From.ID, err)
			h.reply(msg.Chat.ID, 0, "Something went wrong.")
			return
		}
		h.reply(msg.Chat.ID, 0, fmt.Sprintf("You saved %d items.", count))

	case "list":
		items, err := h.service.Recent(msg.From.ID, 5)
		if err != nil {
			log.Printf("list items failed: user=%d err=%v", msg.From.ID, err)
			h.reply(msg.Chat.ID, 0, "Something went wrong.")
			return
		}
		if len(items) == 0 {
			h.reply(msg.Chat.ID, 0, "Nothing saved yet.")
			return
		}

		var sb strings.Builder
		for i, item := range items {
			preview := item.Text
			if item.URL != "" {
				preview = item.URL
			}
			if preview == "" {
				preview = "(no text)"
			}
			if len([]rune(preview)) > 80 {
				preview = string([]rune(preview)[:80]) + "..."
			}
			sb.WriteString(fmt.Sprintf("%d. [%s] %s\n", i+1, item.Type, preview))
		}
		h.reply(msg.Chat.ID, 0, sb.String())

	default:
		h.reply(msg.Chat.ID, 0, "Unknown command.")
	}
}

func (h *Handler) reply(chatID int64, replyToMessageID int, text string) {
	m := tgbotapi.NewMessage(chatID, text)
	m.ReplyToMessageID = replyToMessageID
	m.DisableWebPagePreview = true

	_, err := h.api.Send(m)
	if err != nil {
		log.Printf("send message failed: chat=%d err=%v", chatID, err)
	}
}
