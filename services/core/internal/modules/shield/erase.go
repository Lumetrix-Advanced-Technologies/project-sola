package shield

// shield.network_erase_phone (E7, 2026-12-23; security.md §6.5, §6.7; kb/runbooks/privacy.md): a verified
// data-subject request removes one phone's pseudonym from the network ledger (outcomes, placements and blacklist
// reports of every merchant). Operators run it from ops with the request reference; the phone may be given as a
// number (hashed here with the current pepper) or as the HMAC itself (a request forwarded with the pseudonym only,
// or a previous pepper version). The audit row carries the request reference and a prefix of the pseudonym, never
// the number. shield.erase_network_phone, the earlier key, stays as an alias.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// ActNetworkErasePhone is the ops action's key.
const ActNetworkErasePhone = "shield.network_erase_phone"

var hmacHexShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

// networkEraseSpec is the action as the manifest declares it.
var networkEraseSpec = module.ActionSpec{Key: ActNetworkErasePhone, Title: "Erase a phone from the network ledger",
	Description: "Verified data-subject request (privacy@): deletes every network row of one phone — outcomes, placements, blacklist reports and device sightings of every merchant. Give the phone number, or the pseudonym (phone_hmac) when that is all the request carries. The request reference is audited; the number never is.",
	Dangerous:   true, Scope: module.ScopeGlobal,
	InputSchema: obj(map[string]any{
		"phone":      phoneProp,
		"phone_hmac": map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"},
		"reason":     reasonProp,
	}, "reason")}

// NetworkEraseInput is the action's input: phone or phone_hmac, and the request reference.
type NetworkEraseInput struct {
	Phone     string `json:"phone"`
	PhoneHMAC string `json:"phone_hmac"`
	Reason    string `json:"reason"`
}

// NetworkEraseResult is what the operator sees.
type NetworkEraseResult struct {
	PhoneHMACPrefix string `json:"phone_hmac_prefix"` // the first 12 characters of the pseudonym (to match the request's record)
	DeletedRows     int64  `json:"deleted_rows"`
	PepperVersion   int    `json:"pepper_version"`
}

// runNetworkErase is RunAction for ActNetworkErasePhone (and its alias).
func (m *Module) runNetworkErase(ctx context.Context, call module.ActionCall) (any, error) {
	var in NetworkEraseInput
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return nil, apperr.Invalid("invalid input: " + err.Error())
		}
	}
	if call.Key == ActEraseNetworkPhn && strings.TrimSpace(in.Reason) == "" {
		in.Reason = "shield.erase_network_phone (no request reference given)" // the earlier key had no reason field
	}
	return m.svc.eraseNetworkPhoneRequest(ctx, in)
}

func (s *service) eraseNetworkPhoneRequest(ctx context.Context, in NetworkEraseInput) (NetworkEraseResult, error) {
	in.Reason, in.PhoneHMAC = strings.TrimSpace(in.Reason), strings.ToLower(strings.TrimSpace(in.PhoneHMAC))
	if len(in.Reason) < 3 {
		return NetworkEraseResult{}, apperr.Invalid("the request reference is required", apperr.Field("reason", "required", "the privacy@ ticket or request reference"))
	}
	var key string
	switch {
	case in.PhoneHMAC != "" && strings.TrimSpace(in.Phone) != "":
		return NetworkEraseResult{}, apperr.Invalid("give the phone or its pseudonym, not both", apperr.Field("phone_hmac", "conflict", "either phone or phone_hmac"))
	case in.PhoneHMAC != "":
		if !hmacHexShape.MatchString(in.PhoneHMAC) {
			return NetworkEraseResult{}, apperr.Invalid("not a pseudonym", apperr.Field("phone_hmac", "invalid", "64 hexadecimal characters"))
		}
		key = in.PhoneHMAC
	default:
		e164, err := contracts.NormalizePhone(in.Phone)
		if err != nil {
			return NetworkEraseResult{}, err
		}
		key = s.phoneKey(e164)
	}
	n, err := db.TenantWrite(ctx, s.d.DB, routingScope, func(tx pgx.Tx) (int64, error) { return erasePhone(ctx, tx, key) })
	if err != nil {
		return NetworkEraseResult{}, fmt.Errorf("shield: erase network phone: %w", err)
	}
	res := NetworkEraseResult{PhoneHMACPrefix: key[:12], DeletedRows: n, PepperVersion: pepperVersion}
	if err := s.d.Audit.RecordStandalone(ctx, audit.Entry{Action: "shield.network.phone_erased", Resource: "shield.network_phone", ResourceID: res.PhoneHMACPrefix,
		After: map[string]any{"deleted_rows": n, "reason": in.Reason, "by_pseudonym": in.PhoneHMAC != ""}, At: s.now()}); err != nil {
		return res, err
	}
	s.d.Log.Info("shield: network phone erased", "hmac_prefix", res.PhoneHMACPrefix, "rows", n)
	return res, nil
}
