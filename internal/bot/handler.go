package bot

import (
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"secondbrain/internal/model"
	"secondbrain/internal/service"
)

var urlRegexp = regexp.MustCompile(`https?://[^\s]+`)

// Telegram allows at most 1024 characters in a photo/voice/document caption.
const maxCaptionRunes = 1024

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
		h.reply(msg.Chat.ID, 0, "Send me anything you want to remember: text, links, voice messages, photos or files.\n\n/list - last 5 saved items\n/get <id> - send a saved item back, e.g. /get 5\n/count - how many items you saved")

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
		for _, item := range items {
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
			// The real item ID, not the position in the list, so it stays the same for /get.
			sb.WriteString(fmt.Sprintf("#%d [%s] %s\n", item.ID, item.Type, preview))
		}
		sb.WriteString("\nSend /get <id> to open one, e.g. /get ")
		sb.WriteString(strconv.FormatUint(uint64(items[0].ID), 10))
		h.reply(msg.Chat.ID, 0, sb.String())

	case "get":
		h.handleGet(msg)

	default:
		h.reply(msg.Chat.ID, 0, "Unknown command.")
	}
}

// handleGet sends a saved item back to the user: photos as photos, files as files,
// voice as voice, text and links as text. Files are sent by their stored file_id,
// so this works even if the user deleted the original message.
func (h *Handler) handleGet(msg *tgbotapi.Message) {
	arg := strings.TrimPrefix(strings.TrimSpace(msg.CommandArguments()), "#")
	itemID, err := strconv.ParseUint(arg, 10, 32)
	if err != nil || itemID == 0 {
		h.reply(msg.Chat.ID, 0, "Send the item number, e.g. /get 5. Use /list to see numbers.")
		return
	}

	item, err := h.service.Get(msg.From.ID, uint(itemID))
	if errors.Is(err, service.ErrItemNotFound) {
		h.reply(msg.Chat.ID, 0, fmt.Sprintf("Item #%d not found.", itemID))
		return
	}
	if err != nil {
		log.Printf("get item failed: user=%d item=%d err=%v", msg.From.ID, itemID, err)
		h.reply(msg.Chat.ID, 0, "Something went wrong.")
		return
	}

	caption := item.Text
	if len([]rune(caption)) > maxCaptionRunes {
		caption = string([]rune(caption)[:maxCaptionRunes-3]) + "..."
	}

	var toSend tgbotapi.Chattable
	switch item.Type {
	case model.ItemTypePhoto:
		photo := tgbotapi.NewPhoto(msg.Chat.ID, tgbotapi.FileID(item.FileID))
		photo.Caption = caption
		toSend = photo

	case model.ItemTypeVoice:
		voice := tgbotapi.NewVoice(msg.Chat.ID, tgbotapi.FileID(item.FileID))
		voice.Caption = caption
		toSend = voice

	case model.ItemTypeDocument:
		document := tgbotapi.NewDocument(msg.Chat.ID, tgbotapi.FileID(item.FileID))
		document.Caption = caption
		toSend = document

	default:
		// Text and links: the saved text already contains the link; fall back to the URL.
		text := item.Text
		if text == "" {
			text = item.URL
		}
		if text == "" {
			text = "(empty)"
		}
		toSend = tgbotapi.NewMessage(msg.Chat.ID, text)
	}

	_, err = h.api.Send(toSend)
	if err != nil {
		log.Printf("send item failed: user=%d item=%d err=%v", msg.From.ID, itemID, stripURL(err))
		h.reply(msg.Chat.ID, 0, "Could not send this item. The file may no longer be available on Telegram.")
		return
	}
}

func (h *Handler) reply(chatID int64, replyToMessageID int, text string) {
	m := tgbotapi.NewMessage(chatID, text)
	m.ReplyToMessageID = replyToMessageID
	m.DisableWebPagePreview = true

	_, err := h.api.Send(m)
	if err != nil {
		log.Printf("send message failed: chat=%d err=%v", chatID, stripURL(err))
	}
}

// stripURL removes the request URL from network errors before logging.
// Bot API URLs contain the bot token (https://api.telegram.org/bot<TOKEN>/...).
func stripURL(err error) (cleaned error) {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}

	return err
}
