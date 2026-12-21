package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Owner provisioning for POST /ops/v1/tenants.
//
// The owner is a user + membership in the identity module's schema, which ops
// must not write (contract §4 rule 2), and identity exposes no contracts port
// for it. ops therefore calls identity's PUBLIC API — POST /v1/identity/users
// (invite with role owner) — in-process through identity's own Router, as a
// synthetic owner principal of the new tenant carrying the operator's identity
// (so identity's audit row names the operator). No identity package is
// imported; only the module registry and the documented HTTP contract.
//
// PLATFORM REQUEST: identity should provide a typed port
// (e.g. contracts.Directory.ProvisionOwner); ownerProvisioner is shaped so the
// swap is local to this file.

// ownerProvisioner creates (or attaches) the first owner of a tenant.
type ownerProvisioner interface {
	ProvisionOwner(ctx context.Context, tenantID uuid.UUID, in OwnerInput, operator httpx.Principal) (OwnerResult, error)
}

// identityModuleID is the provider of the users API.
const identityModuleID = "identity"

// identityBridge implements ownerProvisioner over identity's Router.
type identityBridge struct {
	reg     *module.Registry
	timeout func() time.Duration

	once    sync.Once
	handler http.Handler
	err     error
}

func (b *identityBridge) router() (http.Handler, error) {
	b.once.Do(func() {
		m, ok := b.reg.Get(identityModuleID)
		if !ok {
			b.err = apperr.Unavailable("identity_unavailable", "the identity module is not registered; cannot create the owner")
			return
		}
		rt, ok := m.(module.Router)
		if !ok {
			b.err = apperr.Unavailable("identity_unavailable", "the identity module has no API")
			return
		}
		r := chi.NewRouter()
		rt.Routes(r)
		b.handler = r
	})
	return b.handler, b.err
}

// bufferedResponse is a minimal in-memory http.ResponseWriter.
type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *bufferedResponse) Header() http.Header { return w.header }
func (w *bufferedResponse) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}
func (w *bufferedResponse) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(b)
}

// ProvisionOwner implements ownerProvisioner.
func (b *identityBridge) ProvisionOwner(ctx context.Context, tenantID uuid.UUID, in OwnerInput, operator httpx.Principal) (OwnerResult, error) {
	h, err := b.router()
	if err != nil {
		return OwnerResult{}, err
	}
	roles := in.roles
	if len(roles) == 0 {
		roles = []string{rbac.Owner}
	}
	body, _ := json.Marshal(map[string]any{"email": in.Email, "name": in.Name, "roles": roles, "password": in.Password})
	if in.Password == "" {
		body, _ = json.Marshal(map[string]any{"email": in.Email, "name": in.Name, "roles": roles})
	}
	cctx, cancel := context.WithTimeout(ctx, b.timeout())
	defer cancel()
	// Synthetic principal: owner of the new tenant, acting as the operator.
	p := httpx.Principal{UserID: operator.UserID, TenantID: tenantID, Roles: []string{rbac.Owner},
		PlatformAdmin: true, Name: operator.Name, Email: operator.Email, Permissions: rbac.All()}
	cctx = httpx.WithPrincipal(cctx, p)
	// A fresh chi route context: the caller's (/ops/v1/tenants) would make
	// chi treat identity's router as a sub-router and route the OUTER path.
	cctx = context.WithValue(cctx, chi.RouteCtxKey, chi.NewRouteContext())
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, "/users", bytes.NewReader(body))
	if err != nil {
		return OwnerResult{}, apperr.Internal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	w := &bufferedResponse{header: http.Header{}}
	h.ServeHTTP(w, req)
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status != http.StatusCreated && w.status != http.StatusOK {
		var pr struct {
			Code   string              `json:"code"`
			Detail string              `json:"detail"`
			Errors []apperr.FieldError `json:"errors"`
		}
		_ = json.Unmarshal(w.body.Bytes(), &pr)
		if pr.Code == "" {
			pr.Code = "owner_provisioning_failed"
		}
		fields := make([]apperr.FieldError, 0, len(pr.Errors))
		for _, f := range pr.Errors {
			f.Field = "owner." + f.Field
			fields = append(fields, f)
		}
		kind := apperr.KindUnprocessable
		if w.status >= 500 {
			kind = apperr.KindUnavailable
		}
		return OwnerResult{}, &apperr.Error{Kind: kind, Code: pr.Code,
			Message: fmt.Sprintf("identity refused the owner (%d): %s", w.status, pr.Detail), Fields: fields}
	}
	var res struct {
		Member struct {
			UserID uuid.UUID `json:"user_id"`
			Email  string    `json:"email"`
			Name   string    `json:"name"`
		} `json:"member"`
		Created           bool   `json:"created"`
		TemporaryPassword string `json:"temporary_password"`
		InvitationSent    bool   `json:"invitation_sent"`
	}
	if err := json.Unmarshal(w.body.Bytes(), &res); err != nil {
		return OwnerResult{}, apperr.Internal(fmt.Errorf("ops: decode identity invite: %w", err))
	}
	return OwnerResult{UserID: res.Member.UserID, Email: res.Member.Email, Name: res.Member.Name,
		Created: res.Created, TemporaryPassword: res.TemporaryPassword, InvitationSent: res.InvitationSent}, nil
}
