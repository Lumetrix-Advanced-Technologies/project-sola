package closer

import (
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ---------------------------------------------------------------------------------------------
// Messaging window rules (Meta policy, security.md §9: modelled as settings)
// ---------------------------------------------------------------------------------------------

// WindowOpen reports whether the customer-service window is open: the customer wrote within hours.
func WindowOpen(lastInbound *time.Time, now time.Time, hours int) bool {
	if lastInbound == nil {
		return false
	}
	if hours <= 0 || hours > MaxMessagingWindowH { // Meta's 24 hours is the ceiling, whatever a setting says
		hours = defaultMessagingWindowH
	}
	return now.Sub(*lastInbound) < time.Duration(hours)*time.Hour
}

// Delivery modes decided by OutboundRule.
const (
	ModeFree     = "free"     // inside the window: any message
	ModeTag      = "tag"      // Messenger/IG outside the window with a message tag (transactional only)
	ModeTemplate = "template" // WhatsApp outside the window: approved template only
)

// Meta's message-tag policy (Messenger Platform "Send a message" and policy overview, read 2026-12-04):
//   - HUMAN_AGENT: a person (never a bot or an automation) answering the customer's message, within 7 days of it;
//     the only tag the Instagram Messaging API supports;
//   - POST_PURCHASE_UPDATE (with CONFIRMED_EVENT_UPDATE and ACCOUNT_UPDATE): "Effective April 27th, 2026, all API
//     requests containing the Message Tags CONFIRMED_EVENT_UPDATE, ACCOUNT_UPDATE, and POST_PURCHASE_UPDATE will
//     receive error code 100." Its replacement, Messenger utility messages, is not available in Bangladesh.
const (
	HumanAgentWindow = 7 * 24 * time.Hour
	TagHumanAgent    = "HUMAN_AGENT"
	TagPostPurchase  = "POST_PURCHASE_UPDATE"
)

// PostPurchaseTagRetiredAt is when Meta stopped accepting POST_PURCHASE_UPDATE (error code 100 afterwards).
var PostPurchaseTagRetiredAt = time.Date(2026, 4, 27, 0, 0, 0, 0, time.UTC)

// Who wrote an outbound message, for OutboundRule.
type OutboundKind int

const (
	// OutboundAutomated: the AI agent, a system notice, an API key or another module (never HUMAN_AGENT).
	OutboundAutomated OutboundKind = iota
	// OutboundHuman: a staff member typed it in the inbox (HUMAN_AGENT within 7 days of the customer's message).
	OutboundHuman
	// OutboundOrderUpdate: an order status update generated from an order event of the customer's own purchase.
	OutboundOrderUpdate
)

// OutboundRule decides how a message may be sent (Meta policy):
//   - inside the 24-hour window anything may be sent;
//   - WhatsApp outside the window: approved templates only;
//   - Messenger / Instagram outside the window, never marketing:
//   - a staff member's reply within 7 days of the customer's last message: HUMAN_AGENT;
//   - an order update from an order event, on Messenger, before Meta retired the tag: POST_PURCHASE_UPDATE;
//   - anything else is refused (outside_messaging_window) with what the owner can do instead.
func OutboundRule(channel, purpose string, kind OutboundKind, windowOpen, hasTemplate bool, lastInbound *time.Time, now time.Time) (mode, tag string, err error) {
	if windowOpen {
		return ModeFree, "", nil
	}
	switch channel {
	case string(contracts.ChannelWhatsApp):
		if hasTemplate {
			return ModeTemplate, "", nil
		}
		return "", "", contracts.ErrOutsideMessagingWindow.WithMessage(
			"WhatsApp allows only approved templates more than 24 hours after the customer's last message; set a template or wait for the customer to write")
	}
	name := channelName(channel)
	if purpose == contracts.PurposeMarketing {
		if hasTemplate {
			return "", "", contracts.ErrOutsideMessagingWindow.WithMessage("%s has no marketing templates outside the 24-hour window", name)
		}
		return "", "", contracts.ErrOutsideMessagingWindow.WithMessage("%s allows no marketing messages more than 24 hours after the customer's last message", name)
	}
	inHumanWindow := lastInbound != nil && now.Sub(*lastInbound) < HumanAgentWindow
	switch {
	case kind == OutboundHuman && inHumanWindow:
		return ModeTag, TagHumanAgent, nil
	case kind == OutboundHuman:
		return "", "", contracts.ErrOutsideMessagingWindow.WithMessage(
			"Meta allows a person's reply on %s only within 7 days of the customer's last message (Human Agent). Ask the customer to message the page again", name)
	case kind == OutboundOrderUpdate && channel == string(contracts.ChannelMessenger) && now.Before(PostPurchaseTagRetiredAt):
		return ModeTag, TagPostPurchase, nil
	case kind == OutboundOrderUpdate:
		return "", "", contracts.ErrOutsideMessagingWindow.WithMessage(
			"Order updates on %s go out only within 24 hours of the customer's last message (Meta retired the POST_PURCHASE_UPDATE tag on 27 April 2026). The order page and SMS still reach the customer", name)
	}
	return "", "", contracts.ErrOutsideMessagingWindow.WithMessage(
		"More than 24 hours after the customer's last message, %s accepts only a person's reply (within 7 days). Automated messages wait until the customer writes again", name)
}

// channelName is how a channel is named in owner-facing messages.
func channelName(ch string) string {
	switch ch {
	case string(contracts.ChannelMessenger):
		return "Messenger"
	case string(contracts.ChannelInstagram):
		return "Instagram"
	case string(contracts.ChannelWhatsApp):
		return "WhatsApp"
	}
	return ch
}

// Private Replies (Messenger Platform, "Private Replies", read 2026-12-04): only one message can be sent to the
// person who commented, within 7 days of the comment.
const (
	PrivateReplyWindow      = 7 * 24 * time.Hour
	CodePrivateReplyUsed    = "private_reply_used"
	CodePrivateReplyExpired = "private_reply_window_closed"
)

// PrivateReplyRule refuses a second private reply to a comment and one sent more than 7 days after the comment
// (commentAt nil: the comment was not received through closer, only the one-reply rule applies).
func PrivateReplyRule(alreadyReplied bool, commentAt *time.Time, now time.Time) error {
	if alreadyReplied {
		return apperr.Unprocessable(CodePrivateReplyUsed, "Meta allows one private reply per comment; continue in the conversation once the customer answers")
	}
	if commentAt != nil && now.Sub(*commentAt) > PrivateReplyWindow {
		return apperr.Unprocessable(CodePrivateReplyExpired, "private replies must be sent within 7 days of the comment")
	}
	return nil
}
