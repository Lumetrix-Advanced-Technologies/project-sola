package try

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// routes mounts the authenticated tenant API at /v1/try. Reads need try.read (every role); assets are
// managed with try.asset.manage; share links (which are bearer secrets) with try.link.manage.
func (m *Module) routes(r chi.Router) {
	read := httpx.Require(PermRead)
	assets := httpx.Require(PermAssetManage)
	links := httpx.Require(PermLinkManage)

	r.With(read).Get("/meta", httpx.H(m.meta))

	r.With(read).Get("/assets", httpx.H(m.listAssets))
	r.With(assets).Post("/assets", httpx.H(m.createAsset))
	r.With(read).Get("/assets/{id}", httpx.H(m.getAsset))
	r.With(assets).Patch("/assets/{id}", httpx.H(m.updateAsset))
	r.With(assets).Delete("/assets/{id}", httpx.H(m.deleteAsset))
	r.With(assets).Post("/assets/{id}/validate", httpx.H(m.validateAsset))

	r.With(read).Get("/share-links", httpx.H(m.listLinks))
	r.With(links).Post("/share-links", httpx.H(m.createLink))
	r.With(read).Get("/share-links/{id}", httpx.H(m.getLink))
	r.With(links).Post("/share-links/{id}/revoke", httpx.H(m.revokeLink))

	r.With(read).Get("/sessions", httpx.H(m.listSessions))
	r.With(read).Get("/analytics", httpx.H(m.analytics))
}

func tenantOf(r *http.Request) (uuid.UUID, error) { return httpx.TenantID(r.Context()) }

// actorOf names the caller for created_by columns.
func actorOf(r *http.Request) string { return audit.ActorFrom(r.Context()).String() }

// canManageLinks reports whether the caller may see link URLs (bearer secrets).
func canManageLinks(r *http.Request) bool {
	p, ok := httpx.PrincipalFrom(r.Context())
	return ok && p.Can(PermLinkManage)
}

func queryEnum(r *http.Request, name string, allowed []string) (string, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return "", nil
	}
	for _, a := range allowed {
		if a == v {
			return v, nil
		}
	}
	return "", apperr.Invalid("invalid filter", apperr.Field(name, "invalid", name+" must be one of "+strings.Join(allowed, ", ")))
}

// ---- meta --------------------------------------------------------------------------------------------------

func (m *Module) meta(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	anchors := map[string][]string{}
	for _, k := range Kinds {
		anchors[k] = Anchors(k)
	}
	p := httpx.MustPrincipal(r.Context())
	return httpx.OK(w, map[string]any{
		"kinds":       Kinds,
		"statuses":    Statuses,
		"event_types": EventTypes,
		"anchors":     anchors,
		"settings":    cfg,
		"flags": map[string]bool{
			FlagViewer3D: m.deps.Flags.Enabled(r.Context(), tid, FlagViewer3D),
			FlagFaceAR:   m.deps.Flags.Enabled(r.Context(), tid, FlagFaceAR),
		},
		"can_manage_assets": p.Can(PermAssetManage),
		"can_manage_links":  p.Can(PermLinkManage),
	})
}

// ---- assets ------------------------------------------------------------------------------------------------

func (m *Module) listAssets(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := assetFilter{}
	if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	if f.Kind, err = queryEnum(r, "kind", Kinds); err != nil {
		return err
	}
	if f.Status, err = queryEnum(r, "status", Statuses); err != nil {
		return err
	}
	var after pageKey
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	if has {
		f.After = &after
	}
	rows, err := m.svc.ListAssets(r.Context(), tid, f, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(a Asset) any { return pageKey{At: a.CreatedAt, ID: a.ID} }))
}

func (m *Module) createAsset(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	var in AssetInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	a, err := m.svc.CreateAsset(r.Context(), tid, in, actorOf(r))
	if err != nil {
		return err
	}
	return httpx.Created(w, a)
}

func (m *Module) getAsset(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	a, err := m.svc.GetAsset(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, a)
}

func (m *Module) updateAsset(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var p AssetPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	a, err := m.svc.UpdateAsset(r.Context(), tid, id, p)
	if err != nil {
		return err
	}
	return httpx.OK(w, a)
}

func (m *Module) deleteAsset(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	if err := m.svc.DeleteAsset(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// validateResponse is POST /assets/{id}/validate: the asset after the check and what the probe saw.
type validateResponse struct {
	Asset Asset      `json:"asset"`
	Probe probeBrief `json:"probe"`
}

type probeBrief struct {
	OK          bool   `json:"ok"`
	Status      int    `json:"http_status,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Detail      string `json:"detail,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   *int64 `json:"size_bytes"`
}

func (m *Module) validateAsset(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	a, res, err := m.svc.validateAsset(r.Context(), tid, id, validateOpts{Final: true})
	if err != nil {
		return err
	}
	return httpx.OK(w, validateResponse{Asset: a, Probe: probeBrief{OK: res.OK, Status: res.Status, Reason: res.Reason, Detail: res.Detail,
		ContentType: res.ContentType, SizeBytes: res.SizeBytes}})
}

func tenantAndID(r *http.Request) (uuid.UUID, uuid.UUID, error) {
	tid, err := tenantOf(r)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	id, err := httpx.URLParamUUID(r, "id")
	return tid, id, err
}

// ---- share links -------------------------------------------------------------------------------------------

func (m *Module) listLinks(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := linkFilter{}
	if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
		return err
	}
	if f.State, err = queryEnum(r, "state", []string{LinkActive, LinkExpired, LinkRevoked}); err != nil {
		return err
	}
	var after pageKey
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	if has {
		f.After = &after
	}
	rows, err := m.svc.ListShareLinks(r.Context(), tid, f, limit+1, canManageLinks(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(l ShareLink) any { return pageKey{At: l.CreatedAt, ID: l.ID} }))
}

func (m *Module) createLink(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	var in ShareLinkInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	l, created, err := m.svc.CreateShareLink(r.Context(), tid, in, actorOf(r))
	if err != nil {
		return err
	}
	reused := !created
	l.Reused = &reused
	if !created {
		return httpx.OK(w, l)
	}
	return httpx.Created(w, l)
}

func (m *Module) getLink(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	l, err := m.svc.GetShareLink(r.Context(), tid, id, canManageLinks(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

func (m *Module) revokeLink(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 && r.Body != nil && r.Body != http.NoBody {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	l, err := m.svc.RevokeShareLink(r.Context(), tid, id, in.Reason)
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

// ---- sessions & analytics ----------------------------------------------------------------------------------

func (m *Module) listSessions(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := sessionFilter{}
	if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	if f.LinkID, err = httpx.QueryUUID(r, "link_id"); err != nil {
		return err
	}
	if f.Device, err = queryEnum(r, "device", []string{DeviceMobile, DeviceTablet, DeviceDesktop, DeviceUnknown}); err != nil {
		return err
	}
	if r.URL.Query().Get("converted") != "" {
		v, err := httpx.QueryBool(r, "converted", false)
		if err != nil {
			return err
		}
		f.Converted = &v
	}
	var after pageKey
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	if has {
		f.After = &after
	}
	rows, err := m.svc.ListSessions(r.Context(), tid, f, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(s Session) any { return pageKey{At: s.StartedAt, ID: s.ID} }))
}

func (m *Module) analytics(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	loc := m.svc.dayZone(r.Context(), tid)
	from, to, err := ResolveRange(r.URL.Query().Get("from"), r.URL.Query().Get("to"), m.deps.Clock.Now(), loc)
	if err != nil {
		return err
	}
	q := AnalyticsQuery{From: from, To: to, Loc: loc}
	if q.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	if q.Limit, err = httpx.QueryInt(r, "limit", defaultTopProducts); err != nil {
		return err
	}
	if q.Limit < 1 || q.Limit > maxTopProducts {
		return apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "limit must be between 1 and 100"))
	}
	a, err := m.svc.Analytics(r.Context(), tid, q)
	if err != nil {
		return err
	}
	return httpx.OK(w, a)
}
