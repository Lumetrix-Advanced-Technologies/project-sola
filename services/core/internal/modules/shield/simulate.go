package shield

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// simulateRequest is the body of POST /v1/shield/simulate and the shield.simulate_score action.
type simulateRequest struct {
	Phone       string             `json:"phone"`
	AmountMinor int64              `json:"amount_minor"`
	TotalMinor  int64              `json:"total_minor"`
	DeliveryFee int64              `json:"delivery_charge_minor"`
	Currency    string             `json:"currency"`
	District    string             `json:"district"`
	Address     *contracts.Address `json:"address"`
	Note        string             `json:"note"`
	Prepaid     bool               `json:"prepaid"`
	Channel     contracts.Channel  `json:"channel"`
	Evidence    *evidenceOverride  `json:"evidence"`
	Settings    map[string]any     `json:"settings"`
}

// simulation is the what-if response: the full assessment plus the inputs used.
type simulation struct {
	Assessment    contracts.Assessment  `json:"assessment"`
	Derived       ScoreResult           `json:"derived"`
	AdvanceFee    *contracts.AdvanceFee `json:"advance_fee"`
	Persisted     bool                  `json:"persisted"`
	SettingsDelta map[string]any        `json:"settings_overrides,omitempty"`
}

func (s *service) simulate(ctx context.Context, tenantID uuid.UUID, in simulateRequest) (simulation, error) {
	if in.AmountMinor < 0 {
		return simulation{}, apperr.Invalid("invalid input", apperr.Field("amount_minor", "invalid", "must be ≥ 0"))
	}
	if err := in.Evidence.validate(); err != nil {
		return simulation{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return simulation{}, err
	}
	if len(in.Settings) > 0 {
		eff, err := s.d.Settings.Effective(ctx, tenantID, ModuleID)
		if err != nil {
			return simulation{}, err
		}
		for k, v := range in.Settings {
			if k == "credentials" {
				return simulation{}, apperr.Invalid("invalid settings", apperr.Field("settings.credentials", "not_allowed", "credentials cannot be simulated"))
			}
			eff[k] = v
		}
		// the platform-wide keys (x-global-only: network_notice_version) are not the workspace's to change: a what-if
		// naming one is refused, and the rest is validated as a workspace layer without them
		if sp, ok := s.d.Settings.Spec(ModuleID); ok {
			for _, p := range sp.GlobalOnly {
				if _, asked := in.Settings[p]; asked {
					return simulation{}, apperr.Invalid("invalid settings", apperr.Field("settings."+p, "not_allowed",
						p+" is platform-wide and cannot be simulated"))
				}
				delete(eff, p)
			}
		}
		tid := tenantID
		if err := s.d.Settings.Validate(ctx, &tid, ModuleID, eff); err != nil {
			return simulation{}, nestFields(err, "settings")
		}
		b, _ := json.Marshal(eff)
		var c2 Settings
		if err := json.Unmarshal(b, &c2); err != nil {
			return simulation{}, apperr.Invalid("invalid settings: " + err.Error())
		}
		if err := c2.Validate(); err != nil {
			return simulation{}, nestFields(err, "settings")
		}
		c2.NetworkNoticeVersion = cfg.NetworkNoticeVersion
		// What-if settings may narrow network access, never widen it: a workspace that does not
		// share with the network must not read it through a simulation (give-to-get, §3.1/§12).
		c2.NetworkParticipation = c2.NetworkParticipation && cfg.NetworkParticipation
		cfg = c2
	}
	addr := contracts.Address{District: in.District, Country: "BD"}
	if in.Address != nil {
		addr = *in.Address
		if addr.District == "" {
			addr.District = in.District
		}
	}
	total := in.TotalMinor
	if total == 0 {
		total = in.AmountMinor
	}
	phone := in.Phone
	if phone != "" {
		if _, err := contracts.NormalizePhone(phone); err != nil {
			return simulation{}, err
		}
	}
	req := assessRequest{OrderID: ids.New(), Phone: phone, AmountMinor: in.AmountMinor, TotalMinor: total, DeliveryMinor: in.DeliveryFee,
		Currency: in.Currency, Channel: in.Channel, Address: addr, Note: in.Note, Prepaid: in.Prepaid, PlacedAt: s.now(), Trigger: "port"}
	ev, err := s.evaluate(ctx, tenantID, cfg, req, in.Evidence)
	if err != nil {
		return simulation{}, err
	}
	out := simulation{Assessment: ev.Assessment.Contract(), Derived: ev.Result, SettingsDelta: in.Settings}
	out.Assessment.OrderID = uuid.Nil
	out.AdvanceFee = out.Assessment.AdvanceFee
	return out, nil
}
