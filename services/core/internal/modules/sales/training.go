package sales

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/deid"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Training provenance and consent on orders (beta D5; D-746, D-1685; closer/training.go has the programme). insertOrder
// writes both from contracts.OrderProvenance: an order imported from a connected platform, or taken in a Meta
// conversation or live session, is never consented; a first-party order (web, checkout, POS, manual) is consented when
// the workspace is opted in as it is taken (contracts.TrainingPolicy, closer's).

// trainingOptIn asks closer whether the workspace is opted in now; false when closer is not installed.
func (s *service) trainingOptIn(ctx context.Context, tenantID uuid.UUID) bool {
	p, err := ports.Get[contracts.TrainingPolicy](s.d.Ports)
	if err != nil {
		return false
	}
	return p.TrainingOptIn(ctx, tenantID)
}

// trainingPort implements contracts.OrderTrainingSource.
type trainingPort struct{ s *service }

var _ contracts.OrderTrainingSource = trainingPort{}

// maxTrainingPage bounds one TrainingRecords call.
const maxTrainingPage = 1000

// TrainingRecords returns the workspace's consented first-party orders, de-identified: no customer, phone, e-mail,
// address lines, notes or ids; the district, the channel, the amounts and the lines as sold (product names are the
// merchant's own catalog copy, with the customer's name removed should one appear in them).
func (p trainingPort) TrainingRecords(ctx context.Context, tenantID uuid.UUID, q contracts.TrainingQuery) ([]contracts.TrainingRecord, error) {
	if q.Limit <= 0 || q.Limit > maxTrainingPage {
		q.Limit = maxTrainingPage
	}
	if !p.s.trainingOptIn(ctx, tenantID) {
		return nil, nil
	}
	var out []contracts.TrainingRecord
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT o.id, o.created_at, o.provenance, o.training_consent, o.channel, o.status, o.currency,
				o.payment_method, o.delivery_zone, coalesce(o.shipping_address->>'district', ''), o.customer_name,
				o.subtotal_minor, o.discount_minor, o.delivery_charge_minor, o.tax_minor, o.total_minor,
				coalesce((SELECT jsonb_agg(jsonb_build_object('name', l.name, 'sku', l.sku, 'qty', l.qty, 'unit_price_minor', l.unit_price_minor,
					'discount_minor', l.discount_minor, 'line_total_minor', l.line_total_minor) ORDER BY l.position)
					FROM sales.order_lines l WHERE l.tenant_id = o.tenant_id AND l.order_id = o.id), '[]'::jsonb)
			  FROM sales.orders o
			 WHERE o.training_consent = 'granted' AND o.provenance = 'owletly' AND o.pii_erased_at IS NULL
			   AND o.created_at >= $1 AND o.created_at < $2 AND (o.created_at, o.id) > ($3, $4)
			 ORDER BY o.created_at, o.id LIMIT $5`, q.Since, q.Until, q.AfterAt, q.AfterID, q.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				r                                                 contracts.TrainingRecord
				channel, status, currency, method, zone, district string
				customer                                          string
				subtotal, discount, delivery, tax, total          int64
				rawLines                                          []byte
			)
			if err := rows.Scan(&r.ID, &r.CreatedAt, &r.Provenance, &r.Consent, &channel, &status, &currency, &method, &zone, &district,
				&customer, &subtotal, &discount, &delivery, &tax, &total, &rawLines); err != nil {
				return err
			}
			var lines []map[string]any
			_ = json.Unmarshal(rawLines, &lines)
			for _, l := range lines {
				if n, ok := l["name"].(string); ok {
					l["name"] = deid.Text(n, customer)
				}
			}
			if lines == nil {
				lines = []map[string]any{}
			}
			r.Kind = contracts.TrainingKindOrder
			r.Fields = map[string]any{"channel": channel, "status": status, "currency": currency, "payment_method": method,
				"delivery_zone": zone, "district": district, "subtotal_minor": subtotal, "discount_minor": discount,
				"delivery_minor": delivery, "tax_minor": tax, "total_minor": total, "lines": lines}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}
