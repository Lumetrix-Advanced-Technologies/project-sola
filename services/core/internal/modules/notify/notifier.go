package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// --- invitations (contracts.Invitations) ----------------------------------------------------------------------

type invitations struct{ s *service }

// SendInvitation implements contracts.Invitations. Sent is true only when a real mail server accepted the email;
// otherwise (no SMTP configured, the setting off, a suppressed address, the server refusing or too slow) identity
// shows the one-time password to the operator instead (A-27 option 1), so nobody is ever locked out by email.
func (i invitations) SendInvitation(ctx context.Context, tenantID uuid.UUID, in contracts.Invitation) (contracts.InvitationResult, error) {
	s := i.s
	cfg := s.settings(ctx, tenantID)
	if !cfg.DeliverInvitations || !s.tr.realEmail() {
		return contracts.InvitationResult{}, nil
	}
	tpl := ""
	switch in.Kind {
	case contracts.InvitationWorkspaceUser:
		tpl = TplInviteUser
	case contracts.InvitationPlatformAdmin:
		tpl = TplInviteAdmin
	case contracts.InvitationPasswordReset:
		tpl = TplPasswordReset
	case contracts.InvitationTwoStepReset:
		tpl = TplTwoStepReset
	default:
		return contracts.InvitationResult{}, fmt.Errorf("notify: unknown invitation kind %q", in.Kind)
	}
	if in.Kind != contracts.InvitationTwoStepReset && in.TemporaryPassword == "" {
		return contracts.InvitationResult{}, errors.New("notify: invitation without a one-time password")
	}
	locale, workspace := "en", in.WorkspaceName
	if tenantID != uuid.Nil {
		if prof, err := s.workspace(ctx, tenantID); err == nil {
			locale = prof.Locale
			if workspace == "" {
				workspace = prof.Name
			}
		}
	}
	login := s.consoleURL(cfg) + "/login"
	if in.Kind == contracts.InvitationPlatformAdmin {
		login = s.opsURL(cfg)
	}
	name := in.Name
	if name == "" {
		name = strings.SplitN(in.Email, "@", 2)[0]
	}
	o := outgoing{TenantID: tenantPtr(tenantID), Channel: ChannelEmail, Template: tpl, Locale: locale, Recipient: in.Email,
		Workspace: workspace, Data: map[string]string{"name": name, "email": in.Email, "workspace": workspace,
			"temporary_password": in.TemporaryPassword, "action_url": login, "security_email": cfg.Email.SecurityAddress}}
	timeout := time.Duration(cfg.InvitationTimeoutSeconds) * time.Second
	sent, m, err := s.sendNow(ctx, o, timeout)
	if err != nil {
		s.d.Log.Warn("notify: invitation not delivered by email", "kind", in.Kind, "to", messaging.MaskEmail(in.Email), "err", err)
		return contracts.InvitationResult{}, nil
	}
	if !sent {
		s.d.Log.Info("notify: invitation not emailed", "kind", in.Kind, "status", m.Status, "reason", m.StatusReason)
		return contracts.InvitationResult{}, nil
	}
	return contracts.InvitationResult{Sent: true, Channel: ChannelEmail}, nil
}

// --- SMS reach (contracts.SMSReach) ---------------------------------------------------------------------------

type smsReach struct{ s *service }

// SMSReachable implements contracts.SMSReach: per member, a verified number and SMS alerts on (Preferences.wants), read
// in the workspace's own transaction, and the number not suppressed for alerts (a STOP reply, a failed delivery, an
// operator's block: blocks), read in a platform transaction because suppressions are platform-wide; never the number.
func (r smsReach) SMSReachable(ctx context.Context, tenantID uuid.UUID, userIDs []uuid.UUID) (map[uuid.UUID]contracts.SMSReachability, error) {
	out := make(map[uuid.UUID]contracts.SMSReachability, len(userIDs))
	if tenantID == uuid.Nil || len(userIDs) == 0 {
		return out, nil
	}
	hashes := map[uuid.UUID]string{} // the verified numbers' suppression hashes
	err := r.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		for _, id := range userIDs {
			p, _, err := r.s.st.preferences(ctx, tx, tenantID, id)
			if err != nil {
				return err
			}
			verified := p.SMSPhone != "" && p.SMSPhoneVerifiedAt != nil
			out[id] = contracts.SMSReachability{Verified: verified, Alerts: verified && p.wants(ChannelSMS, CatAlerts)}
			if verified {
				hashes[id] = addressHash(r.s.pepper, ChannelSMS, normAddr(ChannelSMS, p.SMSPhone))
			}
		}
		return nil
	})
	if err != nil || len(hashes) == 0 {
		return out, err
	}
	now := r.s.now()
	err = r.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		for id, h := range hashes {
			reason, sup, err := r.s.st.suppressed(ctx, tx, ChannelSMS, h, now)
			if err != nil {
				return err
			}
			if sup && blocks(reason, CatAlerts) {
				got := out[id]
				got.Suppressed, got.Alerts = true, false
				out[id] = got
			}
		}
		return nil
	})
	return out, err
}

// --- notifier (contracts.Notifier) ---------------------------------------------------------------------------

type notifier struct{ s *service }

// Notify implements contracts.Notifier.
func (n notifier) Notify(ctx context.Context, tenantID uuid.UUID, in contracts.Notice) (contracts.NoticeResult, error) {
	t, ok := templates[in.Template]
	if !ok || t.Category == CatTeam || len(t.Secrets) > 0 {
		return contracts.NoticeResult{}, apperr.Invalid("unknown template", apperr.Field("template", "unknown", in.Template))
	}
	switch in.Audience {
	case "", contracts.NoticeOwners:
		if tenantID == uuid.Nil {
			return contracts.NoticeResult{}, apperr.BadRequest("tenant_required", "owners of which workspace?")
		}
		return n.s.notifyMembers(ctx, tenantID, nil, in.Template, in.Data, in.DedupeKey, "")
	case contracts.NoticeUser:
		if tenantID == uuid.Nil || in.UserID == uuid.Nil {
			return contracts.NoticeResult{}, apperr.BadRequest("user_required", "audience user needs a workspace and a user id")
		}
		return n.s.notifyMembers(ctx, tenantID, &in.UserID, in.Template, in.Data, in.DedupeKey, "")
	case contracts.NoticeEmail:
		cfg := n.s.settings(ctx, tenantID)
		data := map[string]string{"name": in.Name, "email": in.Email, "security_email": cfg.Email.SecurityAddress}
		for k, v := range in.Data {
			data[k] = v
		}
		dk := ""
		if in.DedupeKey != "" {
			dk = in.DedupeKey + ":" + addressHash(n.s.pepper, ChannelEmail, in.Email)[:16]
		}
		_, created, err := n.s.enqueue(ctx, outgoing{TenantID: tenantPtr(tenantID), Channel: ChannelEmail, Template: in.Template,
			Recipient: in.Email, Data: data, DedupeKey: dk})
		if err != nil {
			return contracts.NoticeResult{}, err
		}
		if created {
			return contracts.NoticeResult{Queued: 1}, nil
		}
		return contracts.NoticeResult{Skipped: 1}, nil
	}
	return contracts.NoticeResult{}, apperr.Invalid("unknown audience", apperr.Field("audience", "unknown", in.Audience))
}

// workspace resolves the workspace profile through identity's port (lazily: identity may init later).
func (s *service) workspace(ctx context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	w, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return contracts.WorkspaceProfile{}, err
	}
	return w.Profile(ctx, tenantID)
}

func loadTZ(name string) *time.Location {
	if name == "" {
		name = "Asia/Dhaka"
	}
	l, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return l
}

// notifyMembers sends a template to the workspace's owners (or one member) on every channel they accept. Each
// recipient and channel is de-duplicated by dedupe (event redeliveries never send twice).
func (s *service) notifyMembers(ctx context.Context, tenantID uuid.UUID, only *uuid.UUID, tpl string, data map[string]string, dedupe, sourceEvent string) (contracts.NoticeResult, error) {
	var res contracts.NoticeResult
	t := templates[tpl]
	prof, err := s.workspace(ctx, tenantID)
	if err != nil {
		return res, err
	}
	w, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return res, err
	}
	owners, err := w.Owners(ctx, tenantID)
	if err != nil {
		return res, err
	}
	var people []contracts.WorkspaceUser
	for _, o := range owners {
		if only == nil || o.ID == *only {
			people = append(people, o)
		}
	}
	member := false // the one person is not an owner: the footer must not say they own the workspace
	if only != nil && len(people) == 0 {
		// a member who is not an owner (an admin who approves the autopilot's proposals, public beta C5): identity's
		// WorkspaceMembers port resolves any active member by id; without it only owners are reachable
		wm, err := ports.Get[contracts.WorkspaceMembers](s.d.Ports)
		if err != nil {
			return res, apperr.NotFound("member", *only)
		}
		m, ok, err := wm.Member(ctx, tenantID, *only)
		if err != nil {
			return res, err
		}
		if !ok {
			return res, apperr.NotFound("member", *only)
		}
		people = append(people, m.WorkspaceUser)
		member = true
	}
	cfg := s.settings(ctx, tenantID)
	tz := loadTZ(prof.Timezone)
	tid := tenantID
	for _, person := range people {
		var prefs Preferences
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			var err error
			prefs, _, err = s.st.preferences(ctx, tx, tenantID, person.ID)
			return err
		}); err != nil {
			return res, err
		}
		d := map[string]string{"workspace": prof.Name, "name": person.Name}
		for k, v := range data {
			d[k] = v
		}
		if p := d["action_path"]; p != "" && d["action_url"] == "" && strings.HasPrefix(p, "/") {
			d["action_url"] = s.consoleURL(cfg) + p
		}
		uid := person.ID
		for _, ch := range t.Channels {
			if !prefs.wants(ch, t.Category) {
				res.Skipped++
				continue
			}
			rcpt := person.Email
			if ch == ChannelSMS {
				rcpt = prefs.SMSPhone
			}
			dk := ""
			if dedupe != "" {
				dk = clip(dedupe+":"+uid.String(), 200)
			}
			p := prefs
			_, created, err := s.enqueue(ctx, outgoing{TenantID: &tid, Channel: ch, Template: tpl, Data: d,
				Locale: localeFor(prefs.Locale, prof.Locale), Recipient: rcpt, UserID: &uid, Workspace: prof.Name, Member: member,
				DedupeKey: dk, SourceEvent: sourceEvent, Prefs: &p, TZ: tz})
			if err != nil && apperr.From(err).Code == "validation_failed" {
				res.Skipped++ // an owner without a valid address
				continue
			}
			if err != nil {
				return res, err
			}
			if created {
				res.Queued++
			} else {
				res.Skipped++
			}
		}
	}
	return res, nil
}
