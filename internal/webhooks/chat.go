package webhooks

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Webhook formats (ADR-0233): signed JSON, or a chat message.
const (
	formatJSON     = "json"
	formatSlack    = "slack"
	formatDiscord  = "discord"
	formatTelegram = "telegram"
)

const maxChatText = 1500

// checkFormat accepts a known format; Telegram needs its bot address with the chat in it.
func checkFormat(format, raw string) error {
	if !slices.Contains([]string{formatJSON, formatSlack, formatDiscord, formatTelegram}, format) {
		return bad("format", "json, slack, discord or telegram")
	}
	if format != formatTelegram {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "api.telegram.org" || !strings.HasPrefix(u.Path, "/bot") || !strings.HasSuffix(u.Path, "/sendMessage") || u.Query().Get("chat_id") == "" {
		return bad("url", "https://api.telegram.org/bot<token>/sendMessage?chat_id=<chat>")
	}
	return nil
}

// chatText makes one readable line of an event: what happened, to whom, and its plain details.
func chatText(payload string) string {
	var p struct {
		Event   string         `json:"event"`
		Account map[string]any `json:"account"`
		Data    map[string]any `json:"data"`
	}
	_ = json.Unmarshal([]byte(payload), &p)
	parts := []string{"XCP: " + p.Event}
	if p.Account != nil {
		parts = append(parts, fmt.Sprintf("account %v (%v)", p.Account["username"], p.Account["domain"]))
	}
	keys := make([]string, 0, len(p.Data))
	for k, v := range p.Data {
		switch v.(type) {
		case string, float64, bool:
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %v", k, p.Data[k]))
	}
	text := strings.Join(parts, " · ")
	if len(text) > maxChatText {
		text = strings.ToValidUTF8(text[:maxChatText], "") + "…"
	}
	return text
}

// chatMessage is the body and address a chat format posts to.
func chatMessage(format, raw, payload string) ([]byte, string) {
	text := chatText(payload)
	var m map[string]any
	switch format {
	case formatDiscord:
		m = map[string]any{"content": text}
	case formatTelegram:
		u, _ := url.Parse(raw)
		chat := u.Query().Get("chat_id")
		u.RawQuery = ""
		raw = u.String()
		m = map[string]any{"chat_id": chat, "text": text, "disable_web_page_preview": true}
	default: // Slack, Mattermost, Rocket.Chat and Google Chat read "text"
		m = map[string]any{"text": text}
	}
	b, _ := json.Marshal(m)
	return b, raw
}
