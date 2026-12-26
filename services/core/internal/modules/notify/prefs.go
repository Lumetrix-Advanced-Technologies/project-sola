package notify

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Phone verification.
const (
	phoneCodeTTL      = 10 * time.Minute
	phoneCodeAttempts = 5
)

// PreferencesView is GET /v1/notify/preferences: the member's choices plus what the server can do.
type PreferencesView struct {
	Preferences
	SMSAvailable bool             `json:"sms_available"` // a real SMS route exists for the member's country
	Categories   []NotifyCategory `json:"categories"`    // the categories a member may switch off
}

// PreferencesPatch is PUT /v1/notify/preferences (absent fields are unchanged).
type PreferencesPatch struct {
	Email *struct {
		Alerts   *bool `json:"alerts"`
		Billing  *bool `json:"billing"`
		Privacy  *bool `json:"privacy"`
		Feedback *bool `json:"feedback"`
	} `json:"email"`
	SMS *struct {
		Alerts  *bool `json:"alerts"`
		Billing *bool `json:"billing"`
	} `json:"sms"`
	QuietHours *struct {
		Enabled *bool   `json:"enabled"`
		Start   *string `json:"start"`
		End     *string `json:"end"`
		Email   *bool   `json:"email"`
	} `json:"quiet_hours"`
	UrgentBypass *bool   `json:"urgent_bypass"`
	Locale       *string `json:"locale" ts:"'' | 'bn' | 'en'"`
}

func (s *service) preferencesView(ctx context.Context, tenantID, userID uuid.UUID) (PreferencesView, error) {
	var v PreferencesView
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		v.Preferences, _, err = s.st.preferences(ctx, tx, tenantID, userID)
		return err
	})
	v.SMSAvailable = len(s.tr.realSMS()) > 0 || s.d.Config.Env != config.EnvProd
	v.Categories = []string{CatAlerts, CatBilling, CatPrivacy, CatFeedback}
	return v, err
}

// updatePreferences applies a patch (audited). SMS categories need a verified phone.
func (s *service) updatePreferences(ctx context.Context, tenantID, userID uuid.UUID, in PreferencesPatch) (PreferencesView, error) {
	var fes []apperr.FieldError
	if q := in.QuietHours; q != nil {
		for name, v := range map[string]*string{"quiet_hours.start": q.Start, "quiet_hours.end": q.End} {
			if v != nil && *v != "" {
				if _, ok := clock.ParseHHMM(*v); !ok {
					fes = append(fes, apperr.Field(name, "invalid", "use HH:MM (24 hours)"))
				}
			}
		}
	}
	if in.Locale != nil && *in.Locale != "" && *in.Locale != "en" && *in.Locale != "bn" {
		fes = append(fes, apperr.Field("locale", "invalid", "en, bn or empty (the workspace's language)"))
	}
	if len(fes) > 0 {
		return PreferencesView{}, apperr.Invalid("invalid preferences", fes...)
	}
	now := s.now()
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, _, err := s.st.preferences(ctx, tx, tenantID, userID)
		if err != nil {
			return err
		}
		before := p
		if e := in.Email; e != nil {
			setb(&p.Email.Alerts, e.Alerts)
			setb(&p.Email.Billing, e.Billing)
			setb(&p.Email.Privacy, e.Privacy)
			setb(&p.Email.Feedback, e.Feedback)
		}
		if sm := in.SMS; sm != nil {
			setb(&p.SMS.Alerts, sm.Alerts)
			setb(&p.SMS.Billing, sm.Billing)
			if (p.SMS.Alerts || p.SMS.Billing) && p.SMSPhoneVerifiedAt == nil {
				return apperr.Conflict("phone_not_verified", "verify a phone number first (POST /v1/notify/preferences/phone)")
			}
		}
		if q := in.QuietHours; q != nil {
			setb(&p.QuietHours.Enabled, q.Enabled)
			sets(&p.QuietHours.Start, q.Start)
			sets(&p.QuietHours.End, q.End)
			setb(&p.QuietHours.Email, q.Email)
			if (p.QuietHours.Start == "") != (p.QuietHours.End == "") {
				return apperr.Invalid("invalid preferences", apperr.Field("quiet_hours", "incomplete", "set both start and end, or neither"))
			}
		}
		setb(&p.UrgentBypass, in.UrgentBypass)
		sets(&p.Locale, in.Locale)
		if err := s.st.savePreferences(ctx, tx, ids.New(), tenantID, userID, p, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.preferences.updated", Resource: "notify.preferences",
			ResourceID: userID.String(), Before: publicPrefs(before), After: publicPrefs(p)})
	})
	if err != nil {
		return PreferencesView{}, err
	}
	return s.preferencesView(ctx, tenantID, userID)
}

func setb(dst *bool, v *bool) {
	if v != nil {
		*dst = *v
	}
}

func sets(dst *string, v *string) {
	if v != nil {
		*dst = *v
	}
}

// publicPrefs is the audit form (the phone masked).
func publicPrefs(p Preferences) map[string]any {
	return map[string]any{"email": p.Email, "sms": p.SMS, "sms_phone": maskIf(p.SMSPhone), "quiet_hours": p.QuietHours,
		"urgent_bypass": p.UrgentBypass, "locale": p.Locale}
}

func maskIf(phone string) string {
	if phone == "" {
		return ""
	}
	return messaging.MaskPhone(phone)
}

// phoneCodeHash binds a code to the member and the number.
func (s *service) phoneCodeHash(tenantID, userID uuid.UUID, phone, code string) string {
	m := hmac.New(sha256.New, s.pepper)
	m.Write([]byte("notify-phone-code:" + tenantID.String() + ":" + userID.String() + ":" + phone + ":" + code))
	return hex.EncodeToString(m.Sum(nil))
}

// PhoneStart is the answer to POST /v1/notify/preferences/phone.
type PhoneStart struct {
	PendingPhone string    `json:"pending_phone"` // masked
	ExpiresAt    time.Time `json:"expires_at"`
	Channel      string    `json:"channel" ts:"'sms'"`
	Simulated    bool      `json:"simulated"` // dev / test: no real SMS left the server
}

// startPhoneVerification texts a 6-digit code to phone (rate limited; production needs a real SMS route).
func (s *service) startPhoneVerification(ctx context.Context, tenantID, userID uuid.UUID, raw, locale string) (PhoneStart, error) {
	phone, err := normPhone(raw)
	if err != nil {
		return PhoneStart{}, apperr.Invalid("invalid phone", apperr.Field("phone", "invalid_phone", "a mobile number, +8801XXXXXXXXX or +<country><number>"))
	}
	cfg := s.settings(ctx, tenantID)
	routes := s.tr.smsRoute(cfg.SMSRoutes, phone)
	if s.d.Config.Env == config.EnvProd && !routes[0].Real() {
		return PhoneStart{}, apperr.Conflict("sms_not_available", "Owletly cannot send SMS to this country yet")
	}
	if !s.d.Flags.Enabled(ctx, tenantID, FlagSMS) {
		return PhoneStart{}, apperr.Unavailable("sms_paused", "SMS sending is paused right now; try again later")
	}
	d, err := cache.RateLimit(ctx, s.d.Cache, "notify:phone-code:"+tenantID.String()+":"+userID.String(),
		cache.Rate{Limit: cfg.Limits.PhoneCodesPerHour, Per: time.Hour})
	if err == nil && !d.Allowed {
		return PhoneStart{}, apperr.RateLimited("too many codes requested; try again later").WithMeta("retry_after", int(d.RetryAfter.Seconds())+1)
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return PhoneStart{}, err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	now := s.now()
	exp := now.Add(phoneCodeTTL)
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, _, err := s.st.preferences(ctx, tx, tenantID, userID)
		if err != nil {
			return err
		}
		p.PendingPhone, p.pendingCodeHash, p.pendingExpiresAt, p.pendingAttempts = phone, s.phoneCodeHash(tenantID, userID, phone, code), &exp, 0
		if err := s.st.savePreferences(ctx, tx, ids.New(), tenantID, userID, p, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.phone.code_sent", Resource: "notify.preferences",
			ResourceID: userID.String(), After: map[string]any{"phone": messaging.MaskPhone(phone)}})
	})
	if err != nil {
		return PhoneStart{}, err
	}
	uid := userID
	if locale == "" {
		if prof, err := s.workspace(ctx, tenantID); err == nil {
			locale = prof.Locale // the code arrives in the workspace's language unless the member asked otherwise
		}
	}
	real, m, err := s.sendNow(ctx, outgoing{TenantID: &tenantID, Channel: ChannelSMS, Template: TplPhoneCode, Locale: locale,
		Recipient: phone, UserID: &uid, Data: map[string]string{"code": code}}, 30*time.Second)
	if err != nil {
		return PhoneStart{}, apperr.Unavailable("sms_failed", "the code could not be sent; check the number and try again").Wrap(err)
	}
	if m.Status == StatusSuppressed {
		return PhoneStart{}, apperr.Conflict("phone_opted_out", "this number replied STOP; it cannot receive Owletly SMS")
	}
	return PhoneStart{PendingPhone: messaging.MaskPhone(phone), ExpiresAt: exp, Channel: ChannelSMS, Simulated: !real}, nil
}

// verifyPhone checks a code; five wrong codes void it.
func (s *service) verifyPhone(ctx context.Context, tenantID, userID uuid.UUID, code string) (PreferencesView, error) {
	now := s.now()
	var outcome error
	verified := ""
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, _, err := s.st.preferences(ctx, tx, tenantID, userID)
		if err != nil {
			return err
		}
		if p.PendingPhone == "" || p.pendingExpiresAt == nil || now.After(*p.pendingExpiresAt) || p.pendingAttempts >= phoneCodeAttempts {
			outcome = apperr.Conflict("no_pending_code", "request a new code first")
			return nil
		}
		if !hmac.Equal([]byte(s.phoneCodeHash(tenantID, userID, p.PendingPhone, code)), []byte(p.pendingCodeHash)) {
			p.pendingAttempts++
			outcome = apperr.BadRequest("invalid_code", "the code is not correct")
			return s.st.savePreferences(ctx, tx, ids.New(), tenantID, userID, p, now)
		}
		p.SMSPhone, p.SMSPhoneVerifiedAt = p.PendingPhone, &now
		p.PendingPhone, p.pendingCodeHash, p.pendingExpiresAt, p.pendingAttempts = "", "", nil, 0
		if err := s.st.savePreferences(ctx, tx, ids.New(), tenantID, userID, p, now); err != nil {
			return err
		}
		verified = p.SMSPhone
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.phone.verified", Resource: "notify.preferences",
			ResourceID: userID.String(), After: map[string]any{"phone": messaging.MaskPhone(p.SMSPhone)}})
	})
	if err != nil {
		return PreferencesView{}, err
	}
	if outcome != nil {
		return PreferencesView{}, outcome
	}
	// the number proved it can receive: an opt-out left by an earlier holder of the number no longer applies
	if _, err := s.unsuppress(ctx, ChannelSMS, verified); err != nil {
		return PreferencesView{}, err
	}
	return s.preferencesView(ctx, tenantID, userID)
}

// removePhone forgets the member's number and turns their SMS categories off.
func (s *service) removePhone(ctx context.Context, tenantID, userID uuid.UUID) (PreferencesView, error) {
	now := s.now()
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, _, err := s.st.preferences(ctx, tx, tenantID, userID)
		if err != nil {
			return err
		}
		old := p.SMSPhone
		p.SMSPhone, p.SMSPhoneVerifiedAt, p.SMS.Alerts, p.SMS.Billing = "", nil, false, false
		p.PendingPhone, p.pendingCodeHash, p.pendingExpiresAt, p.pendingAttempts = "", "", nil, 0
		if err := s.st.savePreferences(ctx, tx, ids.New(), tenantID, userID, p, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.phone.removed", Resource: "notify.preferences",
			ResourceID: userID.String(), Before: map[string]any{"phone": maskIf(old)}})
	})
	if err != nil {
		return PreferencesView{}, err
	}
	return s.preferencesView(ctx, tenantID, userID)
}

// applyUnsubscribe turns one category off for one member on one channel (the signed link in an email).
func (s *service) applyUnsubscribe(ctx context.Context, u unsubscribe) error {
	now := s.now()
	return s.d.DB.InTenantTx(ctx, u.TenantID, func(tx pgx.Tx) error {
		p, _, err := s.st.preferences(ctx, tx, u.TenantID, u.UserID)
		if err != nil {
			return err
		}
		off := false
		switch u.Channel + "/" + u.Category {
		case "email/alerts":
			p.Email.Alerts = off
		case "email/billing":
			p.Email.Billing = off
		case "email/privacy":
			p.Email.Privacy = off
		case "email/feedback":
			p.Email.Feedback = off
		case "sms/alerts":
			p.SMS.Alerts = off
		case "sms/billing":
			p.SMS.Billing = off
		default:
			return apperr.BadRequest("invalid_link", "this link is invalid or has expired")
		}
		if err := s.st.savePreferences(ctx, tx, ids.New(), u.TenantID, u.UserID, p, now); err != nil {
			return err
		}
		return s.d.Audit.Record(audit.WithActor(ctx, audit.Actor{Type: audit.ActorUser, ID: u.UserID.String(), Name: "unsubscribe link"}), tx,
			audit.Entry{Action: "notify.preferences.unsubscribed", Resource: "notify.preferences", ResourceID: u.UserID.String(),
				After: map[string]any{"channel": u.Channel, "category": u.Category}})
	})
}
