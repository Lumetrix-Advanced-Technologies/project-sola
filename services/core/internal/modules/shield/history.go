package shield

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// brainDistrict asks owletly-brain (heuristic fallback when unconfigured) for the district of an address.
func (s *service) brainDistrict(ctx context.Context, a contracts.Address) string {
	if s.d.Integr == nil {
		return ""
	}
	bctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	u, err := s.d.Integr.Brain().Understand(bctx, brain.UnderstandRequest{Text: a.String(), Context: map[string]any{"purpose": "address_district"}})
	if err != nil {
		return ""
	}
	return u.Entities.District
}

type historyResult struct {
	provider string
	h        courier.History
	err      error
}

// courierHistory implements fraud-scoring §3.2: cached per tenant + phone_hmac,
// parallel lookups with a timeout; a failure contributes 0 and TELEMETRY_DEGRADED.
func (s *service) courierHistory(ctx context.Context, tenantID uuid.UUID, cfg Settings, e164, phoneHMAC string) (int, int, map[string]any, []DegradedProvider) {
	providers := cfg.HistoryProviders()
	snap := map[string]any{}
	if len(providers) == 0 {
		return 0, 0, snap, nil
	}
	var cached map[string]cachedHistory
	_ = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		cached, err = s.st.cachedHistories(ctx, tx, phoneHMAC)
		return err
	})
	now := s.now()
	ttl := time.Duration(cfg.CourierHistoryCacheTTLHours) * time.Hour
	dc, rc := 0, 0
	var todo []string
	for _, p := range providers {
		if h, ok := cached[p]; ok && ttl > 0 && now.Sub(h.FetchedAt) < ttl {
			dc += h.Delivered
			rc += h.Returned
			snap[p] = map[string]any{"delivered": h.Delivered, "returned": h.Returned, "cached": true}
			continue
		}
		todo = append(todo, p)
	}
	results := make([]historyResult, len(todo))
	var wg sync.WaitGroup
	timeout := time.Duration(cfg.CourierHistoryTimeoutMS) * time.Millisecond
	for i, p := range todo {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			results[i].provider = name
			prov, err := s.d.Integr.Courier(name, cfg.Credentials.Provider(name))
			if err != nil {
				results[i].err = err
				return
			}
			cctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			type out struct {
				h   courier.History
				err error
			}
			ch := make(chan out, 1)
			go func() {
				h, err := prov.CustomerHistory(cctx, e164)
				ch <- out{h, err}
			}()
			select {
			case o := <-ch:
				results[i].h, results[i].err = o.h, o.err
			case <-cctx.Done():
				results[i].err = context.DeadlineExceeded
			}
		}(i, p)
	}
	wg.Wait()
	var degraded []DegradedProvider
	var fresh []cachedHistory
	for _, r := range results {
		switch {
		case r.err == nil:
			dc += r.h.Delivered
			rc += r.h.Returned
			snap[r.provider] = map[string]any{"delivered": r.h.Delivered, "returned": r.h.Returned, "cached": false}
			fresh = append(fresh, cachedHistory{Provider: r.provider, Delivered: r.h.Delivered, Returned: r.h.Returned,
				Cancelled: r.h.Cancelled, FetchedAt: now})
		case errors.Is(r.err, courier.ErrUnsupported):
			snap[r.provider] = map[string]any{"unsupported": true}
		case apperr.HasCode(r.err, "integration_not_configured"):
			snap[r.provider] = map[string]any{"not_configured": true} // not "configured for the tenant" (§3.2)
		default:
			detail := "unavailable"
			if errors.Is(r.err, context.DeadlineExceeded) {
				detail = "timeout"
			} else if errors.Is(r.err, ikit.ErrUnavailable) {
				detail = "provider error"
			}
			degraded = append(degraded, DegradedProvider{Provider: r.provider, Detail: detail})
			snap[r.provider] = map[string]any{"error": detail}
			inc(s.met.historyErr, r.provider)
			s.d.Log.Warn("shield: courier history lookup failed", "provider", r.provider, "err", r.err)
		}
	}
	if len(fresh) > 0 && ttl > 0 {
		err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			for _, h := range fresh {
				if err := s.st.putHistory(ctx, tx, tenantID, ids.New(), phoneHMAC, h); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			s.d.Log.Warn("shield: courier history cache write failed", "err", err)
		}
	}
	return dc, rc, snap, degraded
}
