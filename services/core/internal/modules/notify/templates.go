package notify

import (
	"bytes"
	"fmt"
	htmltemplate "html/template"
	"net/url"
	"sort"
	"strings"
	"text/template"
)

// The templates are Owletly's own reviewed copy (bn and en): other modules never send free text. Rules: "Owletly" in
// prose (B-01), the sign-off "Lumetrix · Owletly team", never patiHash, never a shopper's personal data, never a
// secret in a stored copy (Secrets are replaced before the message is recorded; Links are kept apart until sent). Data
// values are plain text.

// tmpl is one template.
type tmpl struct {
	ID       string
	Category string
	Urgent   bool     // breaks through quiet hours (when the member allows it)
	Channels []string // channels it may use
	Secrets  []string // data keys never stored
	// Links are data keys that carry a capability link (signed, single use or expiring: the autopilot's approve and stop
	// links). A queued message cannot be sent from a redacted copy, so they are not Secrets: the stored body holds a
	// placeholder (linkPlaceholder), the link itself is kept apart (notify.messages.links, never listed) until the
	// message is final and put into the body only when it is sent (rendered.withLinks).
	Links    []string
	Required []string // data keys that must be non-empty
	Subject  map[string]string
	Body     map[string]string
	SMS      map[string]string
	Action   map[string]string // button label; the URL is data["action_url"]
}

func both(en, bn string) map[string]string { return map[string]string{"en": en, "bn": bn} }

var templates = map[string]tmpl{}

// linkTemplates are the templates with Links, sorted: a failed one is never re-sent (its link is gone).
func linkTemplates() []string {
	var out []string
	for id, t := range templates {
		if len(t.Links) > 0 {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func register(t tmpl) {
	if _, dup := templates[t.ID]; dup {
		panic("notify: template registered twice: " + t.ID)
	}
	templates[t.ID] = t
}

// Template ids.
const (
	TplInviteUser        = "invitation_workspace_user"
	TplInviteAdmin       = "invitation_platform_admin"
	TplPasswordReset     = "password_reset"
	TplTwoStepReset      = "two_step_reset"
	TplTwoStepLocked     = "two_step_locked"
	TplPhoneCode         = "phone_verification"
	TplOversell          = "connect_oversell"
	TplSyncFailed        = "connect_sync_failed"
	TplConnectionErrored = "connect_connection_errored"
	TplWebhookDisabled   = "connect_webhook_disabled"
	TplPrivacyCompleted  = "connect_privacy_completed"
	TplInvoiceIssued     = "billing_invoice_issued"
	TplPastDue           = "billing_past_due"
	TplSuspended         = "billing_suspended"
	TplPaymentFailed     = "billing_payment_failed"
	TplGeneric           = "generic_alert"
	TplFeedbackForward   = "feedback_forward"
	TplFeedbackDigest    = "feedback_digest"
	TplFeedbackResolved  = "feedback_resolved"
	TplTest              = "test_message"
)

// Template ids of identity's self-service account flows (public beta, track E1, E2 and E6; identity/recovery.go).
// email_verify and password_reset_request carry a link whose token is the secret: identity sends them through
// contracts.Notifier (queued), so the link is a Links key, never in the stored copy. identity_closure_confirm is the
// owner's workspace-closure confirmation: its link is a single-use token too, so it is a Links key and the delivery
// log other admins can read never holds it (it used to go through generic_alert, whose action_url is plain data).
const (
	TplClosureConfirm       = "identity_closure_confirm"
	TplEmailVerify          = "email_verify"
	TplPasswordResetRequest = "password_reset_request"
	TplPasswordChanged      = "password_changed"
	TplAccountLocked        = "account_locked"
	TplSignupExisting       = "signup_existing_account"
)

// TplPilotApproval is the autopilot's approval request (public beta C5, pilot/approvals.go): one approver, a signed,
// single-use, expiring link to /public/v1/pilot/decide/{token} (action_url) that shows the proposal; one tap approves or
// rejects it, except money out, which is approved only after signing in to the console. Urgent: it waits for a person.
// The link is the capability: a Links key, so the stored copy (the delivery log) never holds it (BUG-1416).
const TplPilotApproval = "pilot_approval"

// Template ids of the autopilot's daily digest and its anomaly stop (public beta C6 and C7, pilot/digest.go and
// pilot/anomaly.go). pilot_digest is NOT urgent: the person's quiet hours hold it until they end. It carries the
// person's own signed stop link (stop_url, one tap stops the autopilot: it only ever switches things off; a Links key,
// never in the stored copy) and the console's activity page. pilot_anomaly is urgent: an action was paused after an unusual day and waits for an owner.
const (
	TplPilotDigest  = "pilot_digest"
	TplPilotAnomaly = "pilot_anomaly"
)

// Template ids of shield's advance-fee refund clock (BUG-0503).
const (
	TplAdvanceRefundDue     = "shield_advance_refund_due"
	TplAdvanceRefundOverdue = "shield_advance_refund_overdue"
)

var (
	emailOnly = []string{ChannelEmail}
	smsOnly   = []string{ChannelSMS}
	emailSMS  = []string{ChannelEmail, ChannelSMS}
)

func init() {
	register(tmpl{ID: TplInviteUser, Category: CatAccount, Channels: emailOnly, Secrets: []string{"temporary_password"},
		Required: []string{"email", "temporary_password", "workspace"},
		Subject:  both("You're invited to {{.workspace}} on Owletly", "Owletly-তে {{.workspace}}-এ আপনাকে আমন্ত্রণ জানানো হয়েছে"),
		Body: both("Hello {{.name}},\n\nYou have been added to {{.workspace}} on Owletly. Sign in with:\n\nEmail: {{.email}}\nOne-time password: {{.temporary_password}}\n\nYou will choose your own password when you sign in. The one-time password works only once. If you did not expect this invitation, you can ignore this email.",
			"প্রিয় {{.name}},\n\nOwletly-তে {{.workspace}}-এ আপনাকে যুক্ত করা হয়েছে। সাইন ইন করুন:\n\nইমেইল: {{.email}}\nএককালীন পাসওয়ার্ড: {{.temporary_password}}\n\nসাইন ইন করার সময় আপনি নিজের পাসওয়ার্ড বেছে নেবেন। এককালীন পাসওয়ার্ডটি শুধু একবার কাজ করে। আমন্ত্রণটি প্রত্যাশিত না হলে এই ইমেইলটি উপেক্ষা করতে পারেন।"),
		Action: both("Sign in", "সাইন ইন করুন")})
	register(tmpl{ID: TplInviteAdmin, Category: CatAccount, Channels: emailOnly, Secrets: []string{"temporary_password"},
		Required: []string{"email", "temporary_password"},
		Subject:  both("Your Owletly operator account", "আপনার Owletly অপারেটর অ্যাকাউন্ট"),
		Body: both("Hello {{.name}},\n\nAn Owletly operator account was created for you.\n\nEmail: {{.email}}\nOne-time password: {{.temporary_password}}\n\nSign in to the ops console, choose your own password and set up two-step login: operators cannot use ops without it.",
			"প্রিয় {{.name}},\n\nআপনার জন্য একটি Owletly অপারেটর অ্যাকাউন্ট তৈরি করা হয়েছে।\n\nইমেইল: {{.email}}\nএককালীন পাসওয়ার্ড: {{.temporary_password}}\n\nops কনসোলে সাইন ইন করে নিজের পাসওয়ার্ড বেছে নিন এবং দুই-ধাপের লগইন চালু করুন: এটি ছাড়া অপারেটররা ops ব্যবহার করতে পারেন না।"),
		Action: both("Open ops", "ops খুলুন")})
	register(tmpl{ID: TplPasswordReset, Category: CatAccount, Channels: emailOnly, Secrets: []string{"temporary_password"},
		Required: []string{"email", "temporary_password"},
		Subject:  both("Your Owletly password was reset", "আপনার Owletly পাসওয়ার্ড রিসেট করা হয়েছে"),
		Body: both("Hello {{.name}},\n\nAn Owletly operator reset the password of your account.\n\nEmail: {{.email}}\nOne-time password: {{.temporary_password}}\n\nSign in and choose a new password. If you did not ask for this, tell us at once: {{.security_email}}.",
			"প্রিয় {{.name}},\n\nএকজন Owletly অপারেটর আপনার অ্যাকাউন্টের পাসওয়ার্ড রিসেট করেছেন।\n\nইমেইল: {{.email}}\nএককালীন পাসওয়ার্ড: {{.temporary_password}}\n\nসাইন ইন করে নতুন পাসওয়ার্ড বেছে নিন। আপনি এটি না চাইলে এখনই আমাদের জানান: {{.security_email}}।"),
		Action: both("Sign in", "সাইন ইন করুন")})
	register(tmpl{ID: TplTwoStepReset, Category: CatAccount, Channels: emailOnly, Required: []string{"email"},
		Subject: both("Two-step login was turned off on your Owletly account", "আপনার Owletly অ্যাকাউন্টে দুই-ধাপের লগইন বন্ধ করা হয়েছে"),
		Body: both("Hello {{.name}},\n\nAn Owletly operator turned off two-step login for {{.email}}, for example after a lost phone. Sign in with your password and set up two-step login again right away.\n\nIf you did not ask for this, tell us at once: {{.security_email}}.",
			"প্রিয় {{.name}},\n\nএকজন Owletly অপারেটর {{.email}}-এর দুই-ধাপের লগইন বন্ধ করেছেন, যেমন ফোন হারালে করা হয়। পাসওয়ার্ড দিয়ে সাইন ইন করে এখনই আবার দুই-ধাপের লগইন চালু করুন।\n\nআপনি এটি না চাইলে এখনই আমাদের জানান: {{.security_email}}।"),
		Action: both("Sign in", "সাইন ইন করুন")})
	// review 2026-12-08: identity locks two-step sign-in after 10 wrong codes in a week and tells the holder once
	register(tmpl{ID: TplTwoStepLocked, Category: CatAccount, Urgent: true, Channels: emailOnly, Required: []string{"email", "failures", "locked_until"},
		Subject: both("Someone is trying to sign in to your Owletly account", "কেউ আপনার Owletly অ্যাকাউন্টে সাইন ইন করার চেষ্টা করছে"),
		Body: both("Hello {{.name}},\n\nSomeone signed in to {{.email}} with the right password, then entered a wrong two-step login code {{.failures}} times. To protect the account, Owletly has paused sign-in to it until {{.locked_until}}.\n\nIf this was you, wait until then and use a fresh code from your authenticator app, or a recovery code.\n\nIf it was not you, someone knows your password: change it as soon as you can sign in, and tell us at once: {{.security_email}}.",
			"প্রিয় {{.name}},\n\nকেউ সঠিক পাসওয়ার্ড দিয়ে {{.email}}-এ সাইন ইন করেছে, তারপর {{.failures}} বার ভুল দুই-ধাপের লগইন কোড দিয়েছে। অ্যাকাউন্টটি সুরক্ষিত রাখতে Owletly {{.locked_until}} পর্যন্ত এতে সাইন ইন বন্ধ রেখেছে।\n\nএটি আপনি হলে ততক্ষণ অপেক্ষা করে অথেনটিকেটর অ্যাপের নতুন কোড বা একটি রিকভারি কোড ব্যবহার করুন।\n\nএটি আপনি না হলে আপনার পাসওয়ার্ড অন্য কেউ জানে: সাইন ইন করতে পারলেই পাসওয়ার্ড বদলান এবং এখনই আমাদের জানান: {{.security_email}}।")})
	// beta E1: a self sign-up confirms its address with this link (24 hours) before the owner's first console session
	register(tmpl{ID: TplEmailVerify, Category: CatAccount, Channels: emailOnly, Links: []string{"action_url"}, Required: []string{"email", "action_url"},
		Subject: both("Confirm your email address for Owletly", "Owletly-র জন্য আপনার ইমেইল ঠিকানা নিশ্চিত করুন"),
		Body: both("Hello {{.name}},\n\nConfirm that {{.email}} is yours to finish setting up your Owletly workspace. The link works for {{or .expires_hours \"24\"}} hours.\n\nIf you did not sign up for Owletly, you can ignore this email: nothing happens without the link.",
			"প্রিয় {{.name}},\n\nআপনার Owletly ওয়ার্কস্পেস চালু করতে নিশ্চিত করুন যে {{.email}} আপনারই ঠিকানা। লিঙ্কটি {{or .expires_hours \"24\"}} ঘণ্টা কাজ করবে।\n\nআপনি Owletly-তে সাইন আপ না করে থাকলে এই ইমেইলটি উপেক্ষা করতে পারেন: লিঙ্ক ছাড়া কিছুই ঘটবে না।"),
		Action: both("Confirm email address", "ইমেইল ঠিকানা নিশ্চিত করুন")})
	// beta E2: the self-service password reset link (single use, 30 minutes)
	register(tmpl{ID: TplPasswordResetRequest, Category: CatAccount, Urgent: true, Channels: emailOnly, Links: []string{"action_url"},
		Required: []string{"email", "action_url"},
		Subject:  both("Reset your Owletly password", "আপনার Owletly পাসওয়ার্ড রিসেট করুন"),
		Body: both("Hello {{.name}},\n\nSomeone asked to reset the password of the Owletly account {{.email}}. If that was you, choose a new password with the link below: it works once, for {{or .expires_minutes \"30\"}} minutes.\n\nIf you did not ask for this, ignore this email: your password stays as it is. If it keeps happening, tell us: {{.security_email}}.",
			"প্রিয় {{.name}},\n\nকেউ Owletly অ্যাকাউন্ট {{.email}}-এর পাসওয়ার্ড রিসেট করতে চেয়েছে। এটি আপনি হলে নিচের লিঙ্ক দিয়ে নতুন পাসওয়ার্ড বেছে নিন: লিঙ্কটি একবার, {{or .expires_minutes \"30\"}} মিনিটের জন্য কাজ করবে।\n\nআপনি এটি না চাইলে এই ইমেইলটি উপেক্ষা করুন: আপনার পাসওয়ার্ড যেমন আছে তেমনই থাকবে। বারবার ঘটলে আমাদের জানান: {{.security_email}}।"),
		Action: both("Choose a new password", "নতুন পাসওয়ার্ড বেছে নিন")})
	// beta E2: after a reset by link every other sign-in ended; the holder is told whichever way it happened
	register(tmpl{ID: TplPasswordChanged, Category: CatAccount, Urgent: true, Channels: emailOnly, Required: []string{"email"},
		Subject: both("Your Owletly password was changed", "আপনার Owletly পাসওয়ার্ড বদলানো হয়েছে"),
		Body: both("Hello {{.name}},\n\nThe password of {{.email}} was changed{{if .when}} on {{.when}}{{end}}, and every other sign-in to the account was ended.\n\nIf this was you, there is nothing to do. If it was not, someone had access to your email: secure your mailbox, reset the password again from the sign-in page, and tell us at once: {{.security_email}}.",
			"প্রিয় {{.name}},\n\n{{.email}}-এর পাসওয়ার্ড{{if .when}} {{.when}}-এ{{end}} বদলানো হয়েছে এবং অ্যাকাউন্টের অন্য সব সাইন ইন শেষ করা হয়েছে।\n\nএটি আপনি হলে কিছু করার নেই। আপনি না হলে অন্য কেউ আপনার ইমেইলে ঢুকতে পেরেছে: মেইলবক্স সুরক্ষিত করুন, সাইন ইন পাতা থেকে আবার পাসওয়ার্ড রিসেট করুন এবং এখনই আমাদের জানান: {{.security_email}}।")})
	// beta E6: identity pauses password sign-in after repeated wrong passwords and tells the holder once per series of locks
	register(tmpl{ID: TplAccountLocked, Category: CatAccount, Urgent: true, Channels: emailOnly, Required: []string{"email", "failures", "locked_until"},
		Subject: both("Too many wrong passwords: sign-in to your Owletly account is paused", "অনেকবার ভুল পাসওয়ার্ড: আপনার Owletly অ্যাকাউন্টে সাইন ইন সাময়িক বন্ধ"),
		Body: both("Hello {{.name}},\n\nSomeone entered a wrong password for {{.email}} {{.failures}} times. To protect the account, Owletly has paused sign-in to it until {{.locked_until}}.\n\nIf this was you, wait until then and try again, or reset your password from the sign-in page. If it was not you, nobody got in: your password still holds. Tell us if it keeps happening: {{.security_email}}.",
			"প্রিয় {{.name}},\n\nকেউ {{.email}}-এর জন্য {{.failures}} বার ভুল পাসওয়ার্ড দিয়েছে। অ্যাকাউন্টটি সুরক্ষিত রাখতে Owletly {{.locked_until}} পর্যন্ত এতে সাইন ইন বন্ধ রেখেছে।\n\nএটি আপনি হলে ততক্ষণ অপেক্ষা করে আবার চেষ্টা করুন, বা সাইন ইন পাতা থেকে পাসওয়ার্ড রিসেট করুন। আপনি না হলে কেউ ঢুকতে পারেনি: আপনার পাসওয়ার্ড এখনও ঠিক আছে। বারবার ঘটলে আমাদের জানান: {{.security_email}}।")})
	// beta E3: a sign-up with an address that has an account is answered like a new one; the holder is told instead
	register(tmpl{ID: TplSignupExisting, Category: CatAccount, Channels: emailOnly, Required: []string{"email", "action_url"},
		Subject: both("You already have an Owletly account", "আপনার ইতিমধ্যে একটি Owletly অ্যাকাউন্ট আছে"),
		Body: both("Hello {{.name}},\n\nSomeone just tried to create an Owletly workspace with {{.email}}, but this address already has an account, so nothing was created. If that was you, sign in with your password; if you have forgotten it, use \"Forgot your password?\" on the sign-in page.\n\nIf it was not you, nobody got in and there is nothing to do. Tell us if it keeps happening: {{.security_email}}.",
			"প্রিয় {{.name}},\n\nকেউ এইমাত্র {{.email}} দিয়ে একটি Owletly ওয়ার্কস্পেস তৈরি করতে চেয়েছে, কিন্তু এই ঠিকানায় ইতিমধ্যে একটি অ্যাকাউন্ট আছে, তাই কিছুই তৈরি হয়নি। এটি আপনি হলে আপনার পাসওয়ার্ড দিয়ে সাইন ইন করুন; পাসওয়ার্ড ভুলে গেলে সাইন ইন পাতায় \"পাসওয়ার্ড ভুলে গেছেন?\" ব্যবহার করুন।\n\nএটি আপনি না হলে কেউ ঢুকতে পারেনি এবং কিছু করার নেই। বারবার ঘটলে আমাদের জানান: {{.security_email}}।"),
		Action: both("Sign in", "সাইন ইন করুন")})
	register(tmpl{ID: TplPhoneCode, Category: CatAccount, Urgent: true, Channels: smsOnly, Secrets: []string{"code"}, Required: []string{"code"},
		SMS: both("Owletly code: {{.code}}. It confirms this number for your notifications and expires in 10 minutes. Never share it.",
			"Owletly কোড: {{.code}}। এটি নোটিফিকেশনের জন্য এই নম্বর নিশ্চিত করে, ১০ মিনিটে মেয়াদ শেষ। কাউকে জানাবেন না।")})

	register(tmpl{ID: TplOversell, Category: CatAlerts, Urgent: true, Channels: emailSMS, Required: []string{"workspace"},
		Subject: both("Oversold: a product was paused on every channel ({{.workspace}})", "অতিরিক্ত বিক্রি: একটি পণ্য সব চ্যানেলে বন্ধ করা হয়েছে ({{.workspace}})"),
		Body: both("An order came in for a product that had no stock left in {{.workspace}}.{{if .detail}} {{.detail}}{{end}}\n\nOwletly paused the product's listings on {{.links_paused}} channel(s) so it is not sold again. Check the stock, then resume the listings.",
			"{{.workspace}}-এ স্টক শেষ হয়ে যাওয়া একটি পণ্যের অর্ডার এসেছে।{{if .detail}} {{.detail}}{{end}}\n\nপণ্যটি যেন আবার বিক্রি না হয়, তাই Owletly {{.links_paused}}টি চ্যানেলে এর লিস্টিং বন্ধ রেখেছে। স্টক দেখে লিস্টিং আবার চালু করুন।"),
		SMS: both("Owletly: an oversold product in {{.workspace}}. Listings paused on {{.links_paused}} channel(s). Check stock in the console.",
			"Owletly: {{.workspace}}-এ একটি পণ্য অতিরিক্ত বিক্রি হয়েছে। {{.links_paused}}টি চ্যানেলে লিস্টিং বন্ধ। কনসোলে স্টক দেখুন।"),
		Action: both("Review the alert", "সতর্কবার্তা দেখুন")})
	register(tmpl{ID: TplSyncFailed, Category: CatAlerts, Channels: emailSMS, Required: []string{"workspace", "platform"},
		Subject: both("{{.platform}} sync is failing ({{.workspace}})", "{{.platform}} সিঙ্ক ব্যর্থ হচ্ছে ({{.workspace}})"),
		Body: both("Owletly could not sync {{.kind}} with {{.platform}} for {{.workspace}}: {{.failures}} attempts in a row failed (error: {{.error_code}}). Owletly keeps retrying; if the connection must be reconnected, open Apps & channels.",
			"{{.workspace}}-এর জন্য Owletly {{.platform}}-এর সাথে {{.kind}} সিঙ্ক করতে পারছে না: পরপর {{.failures}} বার চেষ্টা ব্যর্থ হয়েছে (ত্রুটি: {{.error_code}})। Owletly আবার চেষ্টা করছে; সংযোগটি আবার যুক্ত করতে হলে Apps & channels খুলুন।"),
		SMS: both("Owletly: {{.platform}} sync failing for {{.workspace}} ({{.failures}} times). Check Apps & channels.",
			"Owletly: {{.workspace}}-এর {{.platform}} সিঙ্ক ব্যর্থ ({{.failures}} বার)। Apps & channels দেখুন।"),
		Action: both("Open Apps & channels", "Apps & channels খুলুন")})
	register(tmpl{ID: TplConnectionErrored, Category: CatAlerts, Channels: emailSMS, Required: []string{"workspace", "platform"},
		Subject: both("{{.display_name}} needs to be reconnected ({{.workspace}})", "{{.display_name}} আবার যুক্ত করতে হবে ({{.workspace}})"),
		Body: both("The {{.platform}} connection {{.display_name}} in {{.workspace}} stopped working{{if .reason}} ({{.reason}}){{end}}. Orders and stock are not synced until it is reconnected.",
			"{{.workspace}}-এর {{.platform}} সংযোগ {{.display_name}} কাজ করা বন্ধ করেছে{{if .reason}} ({{.reason}}){{end}}। আবার যুক্ত না করা পর্যন্ত অর্ডার ও স্টক সিঙ্ক হবে না।"),
		SMS: both("Owletly: the {{.platform}} connection of {{.workspace}} stopped. Reconnect it in Apps & channels.",
			"Owletly: {{.workspace}}-এর {{.platform}} সংযোগ বন্ধ হয়েছে। Apps & channels-এ আবার যুক্ত করুন।"),
		Action: both("Reconnect", "আবার যুক্ত করুন")})
	register(tmpl{ID: TplWebhookDisabled, Category: CatAlerts, Channels: emailOnly, Required: []string{"workspace"},
		Subject: both("A webhook endpoint was turned off ({{.workspace}})", "একটি ওয়েবহুক এন্ডপয়েন্ট বন্ধ করা হয়েছে ({{.workspace}})"),
		Body: both("One of the webhook endpoints of {{.workspace}} was turned off {{if eq .reason \"ops\"}}by Owletly operations{{else}}after {{.failures}} failed deliveries in a row{{end}}. No events are sent to it until you turn it back on under Developer → Webhooks.",
			"{{.workspace}}-এর একটি ওয়েবহুক এন্ডপয়েন্ট {{if eq .reason \"ops\"}}Owletly অপারেশনস বন্ধ করেছে{{else}}পরপর {{.failures}} বার পাঠানো ব্যর্থ হওয়ায় বন্ধ করা হয়েছে{{end}}। Developer → Webhooks-এ আবার চালু না করা পর্যন্ত এতে কোনো ইভেন্ট পাঠানো হবে না।"),
		Action: both("Open webhooks", "ওয়েবহুক খুলুন")})
	register(tmpl{ID: TplPrivacyCompleted, Category: CatPrivacy, Channels: emailOnly, Required: []string{"workspace"},
		Subject: both("Privacy request completed ({{.workspace}})", "গোপনীয়তা অনুরোধ সম্পন্ন হয়েছে ({{.workspace}})"),
		Body: both("A {{.platform}} privacy request for {{.workspace}} was completed ({{.kind}}): {{.orders_redacted}} order(s) redacted, {{.contacts_erased}} contact(s) erased, {{.contacts_kept}} kept because they also came from elsewhere.\n\nReference: {{.request_id}}",
			"{{.workspace}}-এর একটি {{.platform}} গোপনীয়তা অনুরোধ সম্পন্ন হয়েছে ({{.kind}}): {{.orders_redacted}}টি অর্ডারের তথ্য মুছে ফেলা হয়েছে, {{.contacts_erased}}টি কন্টাক্ট মুছে ফেলা হয়েছে, অন্য উৎস থেকেও আসায় {{.contacts_kept}}টি রাখা হয়েছে।\n\nরেফারেন্স: {{.request_id}}"),
		Action: both("Open Apps & channels", "Apps & channels খুলুন")})

	register(tmpl{ID: TplInvoiceIssued, Category: CatBilling, Channels: emailOnly, Required: []string{"workspace", "number", "amount"},
		Subject: both("Owletly invoice {{.number}}: {{.amount}}{{if .due_date}}, due {{.due_date}}{{end}}", "Owletly ইনভয়েস {{.number}}: {{.amount}}{{if .due_date}}, পরিশোধের তারিখ {{.due_date}}{{end}}"),
		Body: both("A new Owletly invoice for {{.workspace}} is ready: {{.number}}, {{.amount}}{{if .due_date}}, due {{.due_date}}{{end}}. You can pay it from Billing in the console.{{if .document_url}}\n\nTax invoice (Mushak-6.3) as PDF, English: {{.document_url}}{{if .document_url_bn}}\nBangla: {{.document_url_bn}}{{end}}\nThe links work for as long as the invoice is kept.{{end}}",
			"{{.workspace}}-এর নতুন Owletly ইনভয়েস তৈরি হয়েছে: {{.number}}, {{.amount}}{{if .due_date}}, পরিশোধের তারিখ {{.due_date}}{{end}}। কনসোলের Billing থেকে পরিশোধ করতে পারেন।{{if .document_url_bn}}\n\nকর চালানপত্র (মূসক-৬.৩) PDF, বাংলা: {{.document_url_bn}}{{if .document_url}}\nইংরেজি: {{.document_url}}{{end}}\nইনভয়েস যতদিন সংরক্ষিত থাকে লিংকগুলো ততদিন কাজ করে।{{end}}"),
		Action: both("Open billing", "বিলিং খুলুন")})
	register(tmpl{ID: TplPastDue, Category: CatBilling, Channels: emailSMS, Required: []string{"workspace"},
		Subject: both("Your Owletly invoice is overdue ({{.workspace}})", "আপনার Owletly ইনভয়েসের মেয়াদ পেরিয়ে গেছে ({{.workspace}})"),
		Body: both("The Owletly subscription of {{.workspace}} has an unpaid invoice{{if .amount}} ({{.amount}}){{end}}. Please pay it from Billing to keep every module running.",
			"{{.workspace}}-এর Owletly সাবস্ক্রিপশনের একটি ইনভয়েস অপরিশোধিত{{if .amount}} ({{.amount}}){{end}}। সব মডিউল চালু রাখতে Billing থেকে পরিশোধ করুন।"),
		SMS: both("Owletly: an invoice for {{.workspace}} is overdue. Please pay it in the console under Billing.",
			"Owletly: {{.workspace}}-এর একটি ইনভয়েসের মেয়াদ পেরিয়েছে। কনসোলের Billing-এ পরিশোধ করুন।"),
		Action: both("Pay now", "এখন পরিশোধ করুন")})
	register(tmpl{ID: TplSuspended, Category: CatBilling, Channels: emailSMS, Required: []string{"workspace"},
		Subject: both("{{.workspace}} is suspended for an unpaid invoice", "অপরিশোধিত ইনভয়েসের জন্য {{.workspace}} স্থগিত করা হয়েছে"),
		Body: both("{{.workspace}} was suspended because its Owletly invoice is still unpaid. Pay it from Billing to reopen the workspace at once; your data is kept.",
			"Owletly ইনভয়েস এখনও অপরিশোধিত থাকায় {{.workspace}} স্থগিত করা হয়েছে। Billing থেকে পরিশোধ করলে ওয়ার্কস্পেস সঙ্গে সঙ্গে আবার খুলবে; আপনার তথ্য রাখা আছে।"),
		SMS: both("Owletly: {{.workspace}} is suspended for an unpaid invoice. Pay it under Billing to reopen it.",
			"Owletly: অপরিশোধিত ইনভয়েসের জন্য {{.workspace}} স্থগিত। আবার খুলতে Billing-এ পরিশোধ করুন।"),
		Action: both("Pay now", "এখন পরিশোধ করুন")})
	register(tmpl{ID: TplPaymentFailed, Category: CatBilling, Channels: emailOnly, Required: []string{"workspace"},
		Subject: both("A payment for Owletly did not go through ({{.workspace}})", "Owletly-র একটি পেমেন্ট সম্পন্ন হয়নি ({{.workspace}})"),
		Body: both("A payment{{if .amount}} of {{.amount}}{{end}} for the Owletly subscription of {{.workspace}} did not go through{{if .reason}} ({{.reason}}){{end}}. You can try again from Billing.",
			"{{.workspace}}-এর Owletly সাবস্ক্রিপশনের{{if .amount}} {{.amount}}{{end}} পেমেন্ট সম্পন্ন হয়নি{{if .reason}} ({{.reason}}){{end}}। Billing থেকে আবার চেষ্টা করতে পারেন।"),
		Action: both("Open billing", "বিলিং খুলুন")})

	// a shopper's advance owed back (Bangladesh: in full, to the original payment, within advance_refund_due_days or
	// 72 h after force majeure; DCOG 2021 ৩.৫.১, ৩.৪.৪): told when Owletly does not refund it (manual: the refund is
	// made in the provider's merchant panel and confirmed under Payments; lost: Owletly asked the provider and lost its
	// answer, so the provider may have made it already and the owners look in the panel before refunding — never told
	// to "refund it there" outright, which could refund the shopper twice, BUG-1002), and again, urgently, when the
	// deadline passed with the money still held
	register(tmpl{ID: TplAdvanceRefundDue, Category: CatAlerts, Channels: emailSMS, Required: []string{"workspace", "amount"},
		Subject: both("{{if .lost}}Check a refund of {{.amount}} to a customer{{else}}Refund {{.amount}} to a customer{{end}}{{if .due}} by {{.due}}{{end}} ({{.workspace}})",
			"{{if .lost}}গ্রাহককে {{.amount}} ফেরত হয়েছে কি না দেখুন{{else}}গ্রাহককে {{.amount}} ফেরত দিন{{end}}{{if .due}}, {{.due}}-এর মধ্যে{{end}} ({{.workspace}})"),
		Body: both("{{if .lost}}Owletly asked {{.manual}} to refund the advance of {{.amount}}{{if .order}} for order {{.order}}{{end}} but did not get {{.manual}}'s answer, so {{.manual}} may already have refunded the customer. Owletly will not send this refund again.{{if .reason}} Reason: {{.reason}}.{{end}}\n\nLook for the refund in your {{.manual}} merchant panel before you refund anything. If it is there, confirm it under Payments, Refunds with {{.manual}}'s reference. If it is not, refund the full amount there{{if .due}} by {{.due}}{{end}}, then confirm it the same way.{{else if .manual}}The advance of {{.amount}}{{if .order}} for order {{.order}}{{end}} must go back to the customer, and Owletly cannot send this refund through {{.manual}} itself.{{if .reason}} Reason: {{.reason}}.{{end}}\n\nRefund the full amount in your {{.manual}} merchant panel{{if .due}} by {{.due}}{{end}}, then confirm it under Payments, Refunds with {{.manual}}'s reference.{{else}}{{if .failure}}Owletly could not refund the advance of {{.amount}}{{if .order}} for order {{.order}}{{end}} automatically ({{.failure}}).{{else}}The advance of {{.amount}}{{if .order}} for order {{.order}}{{end}} must go back to the customer.{{end}}{{if .reason}} Reason: {{.reason}}.{{end}}\n\nRefund the full amount to the customer's original payment{{if .due}} by {{.due}}{{end}}: open the order in Shield and choose \"Refund to the customer\". If Owletly cannot refund it, refund it outside Owletly and record it.{{end}}",
			"{{if .lost}}Owletly {{if .order}}অর্ডার {{.order}}-এর {{end}}{{.amount}} অগ্রিম ফেরত দিতে {{.manual}}-কে অনুরোধ পাঠিয়েছিল, কিন্তু {{.manual}}-এর উত্তর পায়নি, তাই {{.manual}} হয়তো গ্রাহককে টাকা ফেরত দিয়ে ফেলেছে। Owletly এই ফেরত আর পাঠাবে না।{{if .reason}} কারণ: {{.reason}}।{{end}}\n\nকিছু ফেরত দেওয়ার আগে আপনার {{.manual}} মার্চেন্ট প্যানেলে ফেরতটি খুঁজে দেখুন। সেখানে থাকলে Payments-এর Refunds-এ {{.manual}}-এর রেফারেন্স দিয়ে তা নিশ্চিত করুন। না থাকলে সেখান থেকে পুরো টাকা ফেরত দিন{{if .due}}, {{.due}}-এর মধ্যে{{end}}, তারপর একইভাবে নিশ্চিত করুন।{{else if .manual}}{{if .order}}অর্ডার {{.order}}-এর {{end}}{{.amount}} অগ্রিম গ্রাহককে ফেরত দিতে হবে, কিন্তু Owletly এই ফেরত নিজে {{.manual}}-এর মাধ্যমে পাঠাতে পারে না।{{if .reason}} কারণ: {{.reason}}।{{end}}\n\nআপনার {{.manual}} মার্চেন্ট প্যানেল থেকে পুরো টাকা ফেরত দিন{{if .due}}, {{.due}}-এর মধ্যে{{end}}, তারপর Payments-এর Refunds-এ {{.manual}}-এর রেফারেন্স দিয়ে ফেরতটি নিশ্চিত করুন।{{else}}{{if .failure}}{{if .order}}অর্ডার {{.order}}-এর {{end}}{{.amount}} অগ্রিম Owletly স্বয়ংক্রিয়ভাবে ফেরত দিতে পারেনি ({{.failure}})।{{else}}{{if .order}}অর্ডার {{.order}}-এর {{end}}{{.amount}} অগ্রিম গ্রাহককে ফেরত দিতে হবে।{{end}}{{if .reason}} কারণ: {{.reason}}।{{end}}\n\nপুরো টাকা গ্রাহকের আগের পেমেন্টেই ফেরত দিন{{if .due}}, {{.due}}-এর মধ্যে{{end}}: Shield-এ অর্ডারটি খুলে \"Refund to the customer\" বেছে নিন। Owletly ফেরত দিতে না পারলে Owletly-র বাইরে ফেরত দিয়ে তা রেকর্ড করুন।{{end}}"),
		SMS: both("{{if .lost}}Owletly: {{.manual}} may already have refunded {{.amount}}{{if .order}} (order {{.order}}){{end}} to the customer. Check your {{.manual}} panel before refunding{{if .due}} (due {{.due}}){{end}}, then confirm it in Payments.{{else}}Owletly: refund {{.amount}}{{if .order}} (order {{.order}}){{end}} to the customer{{if .due}} by {{.due}}{{end}}.{{if .manual}} Refund it in your {{.manual}} panel, then confirm it in Payments.{{else}} Open Shield in the console.{{end}}{{end}}",
			"{{if .lost}}Owletly: {{.manual}} হয়তো গ্রাহককে {{.amount}}{{if .order}} (অর্ডার {{.order}}){{end}} ফেরত দিয়ে ফেলেছে। ফেরত দেওয়ার আগে আপনার {{.manual}} প্যানেল দেখুন{{if .due}} ({{.due}}-এর মধ্যে){{end}}, তারপর Payments-এ নিশ্চিত করুন।{{else}}Owletly: গ্রাহককে {{.amount}}{{if .order}} (অর্ডার {{.order}}){{end}} ফেরত দিন{{if .due}}, {{.due}}-এর মধ্যে{{end}}।{{if .manual}} আপনার {{.manual}} প্যানেল থেকে ফেরত দিয়ে Payments-এ নিশ্চিত করুন।{{else}} কনসোলে Shield খুলুন।{{end}}{{end}}"),
		Action: both("Open the order", "অর্ডার খুলুন")})
	register(tmpl{ID: TplAdvanceRefundOverdue, Category: CatAlerts, Urgent: true, Channels: emailSMS, Required: []string{"workspace", "amount", "due"},
		Subject: both("Overdue: refund {{.amount}} to a customer now ({{.workspace}})", "মেয়াদ পেরিয়েছে: এখনই গ্রাহককে {{.amount}} ফেরত দিন ({{.workspace}})"),
		Body: both("The advance of {{.amount}}{{if .order}} for order {{.order}}{{end}} had to go back to the customer by {{.due}}, and it is still held{{if .reason}} ({{.reason}}){{end}}. Bangladeshi rules require the full amount back on the customer's original payment by that deadline (Digital Commerce Operation Guidelines 2021): refund it now from Shield. If Owletly cannot refund it, refund it outside Owletly and record it.",
			"{{if .order}}অর্ডার {{.order}}-এর {{end}}{{.amount}} অগ্রিম {{.due}}-এর মধ্যে গ্রাহককে ফেরত দেওয়ার কথা ছিল, কিন্তু টাকা এখনও ফেরত দেওয়া হয়নি{{if .reason}} ({{.reason}}){{end}}। বাংলাদেশের নিয়মে (ডিজিটাল কমার্স পরিচালনা নির্দেশিকা ২০২১) পুরো টাকা এই সময়ের মধ্যে গ্রাহকের আগের পেমেন্টে ফেরত দিতে হয়: এখনই Shield থেকে ফেরত দিন। Owletly ফেরত দিতে না পারলে Owletly-র বাইরে ফেরত দিয়ে তা রেকর্ড করুন।"),
		SMS: both("Owletly: the refund of {{.amount}}{{if .order}} (order {{.order}}){{end}} was due by {{.due}}. Refund the customer now in Shield.",
			"Owletly: {{.amount}}{{if .order}} (অর্ডার {{.order}}){{end}} ফেরতের সময় {{.due}}-এ শেষ হয়েছে। এখনই Shield-এ গ্রাহককে ফেরত দিন।"),
		Action: both("Refund now", "এখনই ফেরত দিন")})

	// public beta C5: the owner-controlled autopilot asks an approver (an owner or an admin) before it acts
	register(tmpl{ID: TplPilotApproval, Category: CatAlerts, Urgent: true, Channels: emailSMS, Links: []string{"action_url"},
		Required: []string{"workspace", "title", "action_url", "expires"},
		Subject: both("Approve or reject: {{.title}}{{if .amount}} ({{.amount}}){{end}} ({{.workspace}})",
			"অনুমোদন করুন বা বাতিল করুন: {{or .title_bn .title}}{{if .amount}} ({{.amount}}){{end}} ({{.workspace}})"),
		Body: both("Hello {{.name}},\n\nThe autopilot of {{.workspace}} asks for your approval before it does this: {{.title}}{{if .amount}}, {{.amount}}{{end}}. It does nothing until you or another approver answers.\n\n{{if .money_out}}Money leaves your business with this action, so it is approved only after you sign in to Owletly{{if .two_step}} with two-step login{{end}}; you can reject it straight from the link.{{else}}Open the link to see what it proposes, then approve or reject it with one tap.{{end}} The link works once, until {{.expires}}; if nobody answers by then, nothing is done.\n\nIf you did not expect this, reject it and check the autopilot's policies in Owletly.",
			"প্রিয় {{.name}},\n\n{{.workspace}}-এর অটোপাইলট এই কাজটি করার আগে আপনার অনুমোদন চাইছে: {{or .title_bn .title}}{{if .amount}}, {{.amount}}{{end}}। আপনি বা অন্য কোনো অনুমোদনকারী উত্তর না দেওয়া পর্যন্ত এটি কিছুই করবে না।\n\n{{if .money_out}}এই কাজে আপনার ব্যবসা থেকে টাকা বাইরে যায়, তাই Owletly-তে সাইন ইন করার পরই{{if .two_step}} (দুই ধাপের লগইনসহ){{end}} এটি অনুমোদন করা যায়; বাতিল সরাসরি লিঙ্ক থেকেই করা যায়।{{else}}লিঙ্কটি খুলে দেখুন এটি কী করতে চায়, তারপর এক ট্যাপে অনুমোদন বা বাতিল করুন।{{end}} লিঙ্কটি একবার, {{.expires}} পর্যন্ত কাজ করবে; ততক্ষণে কেউ উত্তর না দিলে কিছুই করা হবে না।\n\nআপনি এটি আশা না করলে বাতিল করুন এবং Owletly-তে অটোপাইলটের নীতি দেখে নিন।"),
		SMS: both("Owletly autopilot asks: {{.title}}{{if .amount}} {{.amount}}{{end}} ({{.workspace}}). Approve or reject by {{.expires}}: {{.action_url}}",
			"Owletly অটোপাইলট জানতে চায়: {{or .title_bn .title}}{{if .amount}} {{.amount}}{{end}} ({{.workspace}})। {{.expires}}-এর মধ্যে অনুমোদন বা বাতিল করুন: {{.action_url}}"),
		Action: both("See it and decide", "দেখে সিদ্ধান্ত নিন")})

	// public beta C6: once a day, what the autopilot did, with the person's own stop link
	register(tmpl{ID: TplPilotDigest, Category: CatAlerts, Channels: emailSMS, Links: []string{"stop_url"},
		Required: []string{"workspace", "date", "done", "failed", "refused", "waiting", "suggested", "dry_run", "would_act", "would_approve", "pending", "stop_url"},
		Subject: both("Autopilot, {{.date}}: {{.done}} done, {{.waiting}} waiting for you ({{.workspace}})",
			"অটোপাইলট, {{.date}}: {{.done}}টি সম্পন্ন, {{.waiting}}টি আপনার অপেক্ষায় ({{.workspace}})"),
		Body: both("Hello {{.name}},\n\nWhat the autopilot of {{.workspace}} did in the 24 hours to {{.date}}:\n\nDone: {{.done}}\nFailed: {{.failed}}\nNot done (a limit or a refusal): {{.refused}}\nWaiting for an approval: {{.waiting}} ({{.pending}} open in all)\nSuggested to a person: {{.suggested}}\nDry run, nothing ran: {{.dry_run}} (it would have done {{.would_act}} on its own and asked about {{.would_approve}})\n{{if .paused}}\nPaused after an unusual day: {{.paused}}. Look at what it did, then resume them on the Autopilot policies page.\n{{end}}{{if .lines}}\nThe largest:\n{{.lines}}\n{{end}}\nTo stop the autopilot at once, every action off for the whole workspace, open: {{.stop_url}}",
			"প্রিয় {{.name}},\n\n{{.date}} পর্যন্ত ২৪ ঘণ্টায় {{.workspace}}-এর অটোপাইলট যা করেছে:\n\nসম্পন্ন: {{.done}}\nব্যর্থ: {{.failed}}\nকরা হয়নি (সীমা বা প্রত্যাখ্যান): {{.refused}}\nঅনুমোদনের অপেক্ষায়: {{.waiting}} (মোট খোলা {{.pending}})\nকাউকে প্রস্তাব করা হয়েছে: {{.suggested}}\nড্রাই রান, কিছুই চালানো হয়নি: {{.dry_run}} (নিজে করত {{.would_act}}টি, জিজ্ঞেস করত {{.would_approve}}টি)\n{{if .paused}}\nঅস্বাভাবিক দিনের পর থামানো হয়েছে: {{or .paused_bn .paused}}। কী করেছে দেখে অটোপাইলটের নীতির পাতায় আবার চালু করুন।\n{{end}}{{if .lines}}\nসবচেয়ে বড়গুলো:\n{{or .lines_bn .lines}}\n{{end}}\nএখনই অটোপাইলট বন্ধ করতে, পুরো ওয়ার্কস্পেসে সব কাজ বন্ধ, খুলুন: {{.stop_url}}"),
		SMS: both("Owletly autopilot ({{.workspace}}), 24h: {{.done}} done, {{.failed}} failed, {{.waiting}} waiting, {{.dry_run}} dry run. Stop it: {{.stop_url}}",
			"Owletly অটোপাইলট ({{.workspace}}), ২৪ ঘণ্টা: {{.done}} সম্পন্ন, {{.failed}} ব্যর্থ, {{.waiting}} অপেক্ষায়, {{.dry_run}} ড্রাই রান। বন্ধ করুন: {{.stop_url}}"),
		Action: both("Open the activity", "কার্যকলাপ দেখুন")})
	// public beta C7: the anomaly stop paused an action; an owner looks and resumes it
	register(tmpl{ID: TplPilotAnomaly, Category: CatAlerts, Urgent: true, Channels: emailSMS, Required: []string{"workspace", "title", "what"},
		Subject: both("The autopilot paused \"{{.title}}\" after an unusual day ({{.workspace}})",
			"অস্বাভাবিক দিনের পর অটোপাইলট \"{{or .title_bn .title}}\" থামিয়েছে ({{.workspace}})"),
		Body: both("Hello {{.name}},\n\nThe autopilot of {{.workspace}} paused \"{{.title}}\" on its own: {{.what}}. It does nothing more with it until an owner or admin resumes it; the rest of the autopilot runs as before.\n\nLook at what it did on the activity page. If it was right, resume the action on the Autopilot policies page; if not, keep it paused, or stop the autopilot.{{if .incident}} Owletly's operators were told too ({{.incident}}).{{end}}",
			"প্রিয় {{.name}},\n\n{{.workspace}}-এর অটোপাইলট নিজে থেকেই \"{{or .title_bn .title}}\" থামিয়েছে: {{or .what_bn .what}}। কোনো মালিক বা অ্যাডমিন আবার চালু না করা পর্যন্ত এটি এ কাজ আর করবে না; অটোপাইলটের বাকিটা আগের মতোই চলবে।\n\nকার্যকলাপের পাতায় দেখুন কী করেছে। ঠিক থাকলে অটোপাইলটের নীতির পাতায় কাজটি আবার চালু করুন; না হলে থামিয়ে রাখুন বা অটোপাইলট বন্ধ করুন।{{if .incident}} Owletly-র অপারেটরদেরও জানানো হয়েছে ({{.incident}})।{{end}}"),
		SMS: both("Owletly: the autopilot of {{.workspace}} paused \"{{.title}}\" after an unusual day. Check it in Owletly before resuming it.",
			"Owletly: অস্বাভাবিক দিনের পর {{.workspace}}-এর অটোপাইলট \"{{or .title_bn .title}}\" থামিয়েছে। আবার চালুর আগে Owletly-তে দেখে নিন।"),
		Action: both("Open the policies", "নীতি খুলুন")})

	register(tmpl{ID: TplClosureConfirm, Category: CatAccount, Urgent: true, Channels: emailOnly, Links: []string{"action_url"},
		Required: []string{"workspace", "expires", "action_url"},
		Subject:  both("Confirm closing your Owletly workspace", "আপনার Owletly ওয়ার্কস্পেস বন্ধ করা নিশ্চিত করুন"),
		Body: both("You asked to close the workspace {{.workspace}}. Confirm it with the button below (the link works until {{.expires}}). Once confirmed, everything in the workspace is deleted 30 days later; until then any owner can cancel from Settings → Privacy. Owletly keeps its invoices to you for the statutory period.",
			"আপনি {{.workspace}} ওয়ার্কস্পেসটি বন্ধ করতে চেয়েছেন। নিচের বোতামে নিশ্চিত করুন (লিংকটি {{.expires}} পর্যন্ত কাজ করবে)। নিশ্চিত করার ৩০ দিন পরে ওয়ার্কস্পেসের সবকিছু মুছে যাবে; তার আগে যেকোনো মালিক Settings → Privacy থেকে বাতিল করতে পারেন।"),
		Action: both("Confirm closing the workspace", "ওয়ার্কস্পেস বন্ধ করা নিশ্চিত করুন")})

	register(tmpl{ID: TplGeneric, Category: CatAlerts, Channels: emailSMS, Required: []string{"title", "body"},
		Subject: both("{{.title}}", "{{or .title_bn .title}}"),
		Body:    both("{{.body}}", "{{or .body_bn .body}}"),
		SMS:     both("Owletly: {{.title}}", "Owletly: {{or .title_bn .title}}"),
		Action:  both("{{or .action_label \"Open Owletly\"}}", "{{or .action_label \"Owletly খুলুন\"}}")})

	register(tmpl{ID: TplFeedbackForward, Category: CatTeam, Channels: emailOnly, Required: []string{"text", "feedback_id"},
		Subject: both("[Feedback · {{.severity}}] {{.excerpt}}", "[Feedback · {{.severity}}] {{.excerpt}}"),
		Body:    both("New {{.kind}} from {{.user}} ({{.user_email}}) in {{.workspace}}.\n\nSeverity: {{.severity}}\nApp: {{.app}} {{.app_version}}\nPage: {{.page_url}}\nScreenshot: see ops\n{{if .triage}}{{.triage}}\n{{end}}\n{{.text}}\n\nReference: {{.feedback_id}}", ""),
		Action:  both("Triage in ops", "")})
	register(tmpl{ID: TplFeedbackDigest, Category: CatTeam, Channels: emailOnly, Required: []string{"open", "date"},
		Subject: both("Owletly feedback{{if .team}} · {{.team}}{{end}}: {{.open}} open report(s), {{.date}}", ""),
		Body:    both("Open reports: {{.open}} ({{.new_24h}} new in the last 24 hours, {{.blockers}} blocker(s)).\n\n{{.lines}}", ""),
		Action:  both("Triage in ops", "")})
	register(tmpl{ID: TplFeedbackResolved, Category: CatFeedback, Channels: emailOnly, Required: []string{"status_label"},
		Subject: both("Update on your Owletly feedback", "আপনার Owletly মতামতের আপডেট"),
		Body: both("Hello {{.name}},\n\nThank you for your report \"{{.excerpt}}\". Its status is now: {{.status_label}}.{{if .note}}\n\n{{.note}}{{end}}",
			"প্রিয় {{.name}},\n\n\"{{.excerpt}}\" রিপোর্টটির জন্য ধন্যবাদ। এর বর্তমান অবস্থা: {{.status_label}}।{{if .note}}\n\n{{.note}}{{end}}")})
	register(tmpl{ID: TplTest, Category: CatAccount, Channels: emailSMS,
		Subject: both("Owletly test message", "Owletly পরীক্ষামূলক বার্তা"),
		Body: both("This is a test message from Owletly's own email sending ({{.server}}). If you can read it, delivery works.",
			"এটি Owletly-র নিজস্ব ইমেইল পাঠানোর একটি পরীক্ষামূলক বার্তা ({{.server}})। এটি পড়তে পারলে পাঠানো ঠিকমতো কাজ করছে।"),
		SMS: both("Owletly test SMS ({{.server}}). Delivery works.", "Owletly পরীক্ষামূলক SMS ({{.server}})। পাঠানো কাজ করছে।")})

	// compile every template once at start-up: a typo fails the build's tests, never a send
	for _, t := range templates {
		for _, m := range []map[string]string{t.Subject, t.Body, t.SMS, t.Action} {
			for loc, src := range m {
				if _, err := parseText(t.ID+"/"+loc, src); err != nil {
					panic(fmt.Sprintf("notify: template %s/%s: %v", t.ID, loc, err))
				}
			}
		}
	}
}

// TemplateIDs lists every template (ops, docs).
func TemplateIDs() []string {
	out := make([]string, 0, len(templates))
	for id := range templates {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func parseText(name, src string) (*template.Template, error) {
	return template.New(name).Option("missingkey=zero").Parse(src)
}

func execText(name, src string, data map[string]string) (string, error) {
	if src == "" {
		return "", nil
	}
	t, err := parseText(name, src)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	return strings.TrimSpace(b.String()), nil
}

// rendered is a message ready for one channel.
type rendered struct {
	Subject, Text, HTML, SMS string
}

// renderInput carries what the layout needs besides the template's data.
type renderInput struct {
	Locale         string
	Workspace      string
	UnsubscribeURL string
	// Member: the recipient is a member of the workspace who is not one of its owners (an admin told of an approval or
	// the digest), so the footer does not say they own it.
	Member bool
}

// pick returns the locale's text, falling back to English.
func pick(m map[string]string, loc string) string {
	if s := m[loc]; s != "" {
		return s
	}
	return m["en"]
}

// linkPlaceholder stands for a Links value in the stored copy: an absolute URL (so the button survives safeURL) on a
// reserved name that resolves nowhere, and the same in text and in HTML.
func linkPlaceholder(key string) string { return "https://link-removed.invalid/" + key }

// withLinks puts the Links values back in place of their placeholders: the copy that is sent.
func (r rendered) withLinks(links map[string]string) rendered {
	for k, v := range links {
		ph := linkPlaceholder(k)
		r.Subject = strings.ReplaceAll(r.Subject, ph, v)
		r.Text = strings.ReplaceAll(r.Text, ph, v)
		r.SMS = strings.ReplaceAll(r.SMS, ph, v)
		r.HTML = strings.ReplaceAll(r.HTML, ph, htmltemplate.HTMLEscapeString(v))
	}
	return r
}

// render renders t for loc. With redact, Secrets are replaced by a mask and Links by their placeholders (the stored
// copy).
func (t tmpl) render(data map[string]string, in renderInput, redact bool) (rendered, error) {
	for _, k := range t.Required {
		if strings.TrimSpace(data[k]) == "" {
			return rendered{}, fmt.Errorf("notify: template %s needs %q", t.ID, k)
		}
	}
	d := make(map[string]string, len(data)+1)
	for k, v := range data {
		d[k] = v
	}
	if redact {
		for _, k := range t.Secrets {
			if d[k] != "" {
				d[k] = "••••••"
			}
		}
		for _, k := range t.Links {
			if d[k] != "" {
				d[k] = linkPlaceholder(k)
			}
		}
	}
	loc := in.Locale
	var r rendered
	var err error
	name := t.ID + "/" + loc
	if r.Subject, err = execText(name, pick(t.Subject, loc), d); err != nil {
		return r, err
	}
	r.Subject = strings.Join(strings.Fields(r.Subject), " ")
	if r.SMS, err = execText(name, pick(t.SMS, loc), d); err != nil {
		return r, err
	}
	body, err := execText(name, pick(t.Body, loc), d)
	if err != nil || body == "" {
		return r, err
	}
	label, err := execText(name, pick(t.Action, loc), d)
	if err != nil {
		return r, err
	}
	actionURL := safeURL(d["action_url"])
	if actionURL == "" {
		label = ""
	}
	foot := footer(t.Category, loc, in.Workspace, in.Member)
	unsubLabel := map[string]string{"en": "Stop these emails", "bn": "এ ধরনের ইমেইল বন্ধ করুন"}[loc]
	unsub := ""
	if optOutable(t.Category) {
		unsub = safeURL(in.UnsubscribeURL)
	}
	// plain text
	var tb strings.Builder
	tb.WriteString(body)
	if label != "" {
		tb.WriteString("\n\n" + label + ": " + actionURL)
	}
	tb.WriteString("\n\n-- \n" + signOff + "\n" + foot)
	if unsub != "" {
		tb.WriteString("\n" + unsubLabel + ": " + unsub)
	}
	r.Text = tb.String()
	// HTML (escaped by html/template; URLs sanitised)
	var paras [][]string
	for _, p := range strings.Split(body, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			paras = append(paras, strings.Split(p, "\n"))
		}
	}
	var hb bytes.Buffer
	err = htmlLayout.Execute(&hb, map[string]any{"Lang": loc, "Subject": r.Subject, "Paragraphs": paras,
		"ActionURL": actionURL, "ActionLabel": label, "SignOff": signOff, "Footer": foot,
		"UnsubscribeURL": unsub, "UnsubscribeLabel": unsubLabel})
	r.HTML = hb.String()
	return r, err
}

// signOff is the public issuer line (B-01): Lumetrix is the only public entity; patiHash never appears.
const signOff = "Lumetrix · Owletly team"

// footer says why the recipient gets a message: an owner of the workspace, or (member) another member it was sent to
// by id, such as an admin who approves the autopilot (BUG-1420).
func footer(category, loc, workspace string, member bool) string {
	switch category {
	case CatAlerts, CatBilling, CatPrivacy:
		if workspace == "" {
			workspace = "your workspace"
			if loc == "bn" {
				workspace = "আপনার ওয়ার্কস্পেস"
			}
		}
		switch {
		case member && loc == "bn":
			return "আপনি Owletly-তে " + workspace + "-এর একজন সদস্য, তাই এই বার্তাটি পেয়েছেন।"
		case member:
			return "You receive this because you are a member of " + workspace + " on Owletly."
		case loc == "bn":
			return "আপনি Owletly-তে " + workspace + "-এর মালিক, তাই এই বার্তাটি পেয়েছেন।"
		}
		return "You receive this because you own " + workspace + " on Owletly."
	case CatFeedback:
		if loc == "bn" {
			return "আপনি Owletly-তে মতামত পাঠিয়েছেন, তাই এই বার্তাটি পেয়েছেন।"
		}
		return "You receive this because you sent feedback on Owletly."
	case CatTeam:
		return "Internal mail of the Owletly team."
	}
	if loc == "bn" {
		return "Owletly-তে আপনার অ্যাকাউন্টের জন্য এই বার্তাটি পাঠানো হয়েছে।"
	}
	return "This message is about your Owletly account."
}

// safeURL keeps only absolute http(s) URLs.
func safeURL(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return u.String()
}

var htmlLayout = htmltemplate.Must(htmltemplate.New("layout").Parse(`<!doctype html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Subject}}</title></head>
<body style="margin:0;padding:0;background:#F3F8F7;font-family:-apple-system,'Segoe UI',Roboto,'Noto Sans Bengali',Arial,sans-serif">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#F3F8F7;padding:24px 12px"><tr><td align="center">
<table role="presentation" width="560" cellpadding="0" cellspacing="0" style="max-width:560px;width:100%;background:#FFFFFF;border-radius:12px">
<tr><td style="padding:28px 32px 8px;font-size:22px;font-weight:800;color:#0E2E32">Owletly</td></tr>
{{range .Paragraphs}}<tr><td style="padding:8px 32px;font-size:15px;line-height:1.6;color:#26474B">{{range $i, $l := .}}{{if $i}}<br>{{end}}{{$l}}{{end}}</td></tr>
{{end}}{{if .ActionURL}}<tr><td style="padding:16px 32px 8px"><a href="{{.ActionURL}}" style="background:#239588;color:#FFFFFF;text-decoration:none;padding:12px 20px;border-radius:8px;display:inline-block;font-weight:600">{{.ActionLabel}}</a></td></tr>
{{end}}<tr><td style="padding:20px 32px 28px;font-size:13px;line-height:1.5;color:#415F62">{{.SignOff}}<br>{{.Footer}}{{if .UnsubscribeURL}}<br><a href="{{.UnsubscribeURL}}" style="color:#415F62">{{.UnsubscribeLabel}}</a>{{end}}</td></tr>
</table></td></tr></table></body></html>
`))
