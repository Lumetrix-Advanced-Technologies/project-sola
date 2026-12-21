package connect

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Meta connect (ADR-0025 §4, D-744): "Connect Facebook & Instagram" (Facebook Login for Business) and "Connect
// WhatsApp" (Embedded Signup v4, Tech Provider) in owletly connect → Apps & channels. The flows, the sealed tokens,
// the webhook subscriptions and the channel accounts belong to closer (the owner of Meta messaging, ADR-0013); this
// file mounts the owner API on closer's contracts.MetaChannels port (contract §2: modules talk through contracts).
// The Meta catalog is the commerce platform meta_catalog (integrations/commerce/meta_catalog.go) and connects like
// every other platform (POST /connections {"platform": "meta_catalog"}).
//
//	GET  /meta                          status: logins, assets (token expiry, webhook subscription, WhatsApp registration), CAPI
//	POST /meta/{kind}/start             kind facebook | whatsapp → live: JS SDK parameters; simulator: TEST consent page URL
//	POST /meta/facebook/complete        {state, code, page_ids?, instagram_ids?}
//	POST /meta/whatsapp/complete        {state, code, waba_id, phone_number_id, business_id?, pin?}
//	POST /meta/resubscribe              {asset_id?}
//	POST /meta/check                    {login_id?}    token health, re-derive and re-seal, registration retry
//	POST /meta/disconnect               {asset_id | login_id | all, reason?}
//	POST /meta/simulate                 {asset_id, text, kind?, sender_id?, sender_name?, ad_id?} (simulator mode only)
//
// Nothing here returns a token (hints and expiries only). Further Meta files of this package are meta_*.go.
func (m *Module) metaRoutes(r chi.Router) {
	read, manage := httpx.Require(PermRead), httpx.Require(PermManage)
	r.With(read).Get("/meta", httpx.H(m.metaStatus))
	r.With(manage).Post("/meta/{kind}/start", httpx.H(m.metaStart))
	r.With(manage).Post("/meta/facebook/complete", httpx.H(m.metaCompleteFacebook))
	r.With(manage).Post("/meta/whatsapp/complete", httpx.H(m.metaCompleteWhatsApp))
	r.With(manage).Post("/meta/resubscribe", httpx.H(m.metaResubscribe))
	r.With(manage).Post("/meta/check", httpx.H(m.metaCheck))
	r.With(manage).Post("/meta/disconnect", httpx.H(m.metaDisconnect))
	r.With(manage).Post("/meta/simulate", httpx.H(m.metaSimulate))
}

func (m *Module) metaPort() (contracts.MetaChannels, error) {
	p, err := ports.Get[contracts.MetaChannels](m.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("meta_unavailable", "Meta channels (owlKEEPER inbox) are not available")
	}
	return p, nil
}

// metaCall resolves the tenant and the port.
func (m *Module) metaCall(r *http.Request) (uuid.UUID, contracts.MetaChannels, error) {
	tid, err := tenant(r)
	if err != nil {
		return uuid.Nil, nil, err
	}
	p, err := m.metaPort()
	return tid, p, err
}

func (m *Module) metaStatus(w http.ResponseWriter, r *http.Request) error {
	tid, p, err := m.metaCall(r)
	if err != nil {
		return err
	}
	st, err := p.MetaStatus(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

// metaStartBody is the start request: return_path is a console path (never another origin).
type metaStartBody struct {
	ReturnPath string `json:"return_path"`
}

func (m *Module) metaStart(w http.ResponseWriter, r *http.Request) error {
	tid, p, err := m.metaCall(r)
	if err != nil {
		return err
	}
	kind := chi.URLParam(r, "kind")
	if kind != contracts.MetaKindFacebook && kind != contracts.MetaKindWhatsApp {
		return apperr.NotFound("route", nil)
	}
	var in metaStartBody
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	cfg, err := m.svc.settings(r.Context(), uuid.Nil)
	if err != nil {
		return err
	}
	ret, err := m.svc.returnURL(cfg, in.ReturnPath)
	if err != nil {
		return err
	}
	out, err := p.StartMetaConnect(r.Context(), tid, contracts.MetaStartInput{Kind: kind, ReturnURL: ret,
		PublicBaseURL: strings.TrimRight(cfg.CallbackBaseURL, "/")})
	if err != nil {
		return err
	}
	return httpx.Created(w, out)
}

func (m *Module) metaCompleteFacebook(w http.ResponseWriter, r *http.Request) error {
	tid, p, err := m.metaCall(r)
	if err != nil {
		return err
	}
	var in contracts.MetaFacebookComplete
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if len(in.PageIDs) > 50 || len(in.InstagramIDs) > 50 {
		return apperr.Invalid("too many assets", apperr.Field("page_ids", "too_many", "at most 50 pages and 50 Instagram accounts"))
	}
	st, err := p.CompleteFacebook(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

func (m *Module) metaCompleteWhatsApp(w http.ResponseWriter, r *http.Request) error {
	tid, p, err := m.metaCall(r)
	if err != nil {
		return err
	}
	var in contracts.MetaWhatsAppComplete
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	st, err := p.CompleteWhatsApp(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

func (m *Module) metaResubscribe(w http.ResponseWriter, r *http.Request) error {
	tid, p, err := m.metaCall(r)
	if err != nil {
		return err
	}
	var in struct {
		AssetID *uuid.UUID `json:"asset_id"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	st, err := p.ResubscribeMeta(r.Context(), tid, in.AssetID)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

func (m *Module) metaCheck(w http.ResponseWriter, r *http.Request) error {
	tid, p, err := m.metaCall(r)
	if err != nil {
		return err
	}
	var in struct {
		LoginID *uuid.UUID `json:"login_id"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	st, err := p.CheckMetaTokens(r.Context(), tid, in.LoginID)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

func (m *Module) metaDisconnect(w http.ResponseWriter, r *http.Request) error {
	tid, p, err := m.metaCall(r)
	if err != nil {
		return err
	}
	var in contracts.MetaDisconnectInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	st, err := p.DisconnectMeta(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

func (m *Module) metaSimulate(w http.ResponseWriter, r *http.Request) error {
	if !m.svc.d.Integr.Simulated() {
		return apperr.NotFound("route", nil)
	}
	tid, p, err := m.metaCall(r)
	if err != nil {
		return err
	}
	var in contracts.MetaSimulatedInbound
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := p.SimulateMetaInbound(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}
