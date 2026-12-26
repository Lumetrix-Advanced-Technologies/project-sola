package messaging

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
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

// Post sends a plain-text message (no parse mode: the text is user input and must not be interpreted). The URL holds
// the bot token: the transport error, which prints it, is never wrapped.
func (t *telegram) Post(ctx context.Context, text string) error {
	_, err := doOK(ctx, t.http, "telegram", ikit.Request{Method: http.MethodPost, URL: t.base + "/bot" + t.token + "/sendMessage",
		JSON: map[string]any{"chat_id": t.chat, "text": clip(text, 4000), "disable_web_page_preview": true}},
		func(error) error { return errors.New("telegram: request failed") })
	return postErr(err)
}

// postErr is a chat post's outcome: a 2xx whose answer was lost posted the message (posting it again would post it
// twice, BUG-1566).
func postErr(err error) error {
	if isAnswerLost(err) {
		return nil
	}
	return err
}

type slack struct {
	url  string
	http httpDoer
}

func (s *slack) Name() string { return "slack" }

func (s *slack) Post(ctx context.Context, text string) error {
	// Slack mrkdwn: escape the three control characters so user text cannot ping channels or forge links
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(clip(text, 3500))
	_, err := doOK(ctx, s.http, "slack", ikit.Request{Method: http.MethodPost, URL: s.url, JSON: map[string]string{"text": esc}},
		func(error) error { return errors.New("slack: request failed") }) // the webhook URL is the secret
	return postErr(err)
}
