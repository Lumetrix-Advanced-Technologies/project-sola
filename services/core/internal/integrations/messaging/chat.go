package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ChatForwarder posts a short text to the team's chat (feedback forwarding, A-19). Optional: email to the team
// address is the sovereign default; a Telegram bot or a Slack incoming webhook is added only when configured.
type ChatForwarder interface {
	Name() string
	Post(ctx context.Context, text string) error
}

// ChatForwarders returns the configured forwarders (none when nothing is set).
func ChatForwarders(c FeedbackForwardConfig, client *http.Client) []ChatForwarder {
	if client == nil {
		client = defaultHTTP()
	}
	var out []ChatForwarder
	if c.TelegramBotToken != "" && c.TelegramChatID != "" {
		base := strings.TrimRight(c.TelegramURL, "/")
		if base == "" {
			base = "https://api.telegram.org"
		}
		out = append(out, &telegram{base: base, token: c.TelegramBotToken, chat: c.TelegramChatID, http: client})
	}
	if c.SlackWebhookURL != "" {
		out = append(out, &slack{url: c.SlackWebhookURL, http: client})
	}
	return out
}

type telegram struct {
	base, token, chat string
	http              httpDoer
}

func (t *telegram) Name() string { return "telegram" }

// Post sends a plain-text message (no parse mode: the text is user input and must not be interpreted).
func (t *telegram) Post(ctx context.Context, text string) error {
	body, _ := json.Marshal(map[string]any{"chat_id": t.chat, "text": clip(text, 4000), "disable_web_page_preview": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+t.token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.http.Do(req)
	if err != nil {
		// the URL holds the bot token: never wrap the transport error (it prints the URL)
		return fmt.Errorf("telegram: request failed")
	}
	raw := readBody(resp)
	if resp.StatusCode >= 300 {
		return httpStatusError("telegram", resp.StatusCode, raw)
	}
	return nil
}

type slack struct {
	url  string
	http httpDoer
}

func (s *slack) Name() string { return "slack" }

func (s *slack) Post(ctx context.Context, text string) error {
	// Slack mrkdwn: escape the three control characters so user text cannot ping channels or forge links
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(clip(text, 3500))
	body, _ := json.Marshal(map[string]string{"text": esc})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("slack: request failed") // the webhook URL is the secret
	}
	raw := readBody(resp)
	if resp.StatusCode >= 300 {
		return httpStatusError("slack", resp.StatusCode, raw)
	}
	return nil
}
