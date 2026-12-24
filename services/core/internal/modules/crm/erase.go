package crm

// Merchant-facing contact erasure (E7, 2026-12-23; security.md §6.5, §6.7; kb/runbooks/privacy.md): a shopper asks
// the shop to erase them and the shop does it from the console (POST /v1/crm/contacts/{id}/erase, crm.contact.manage).
// The contact and its tombstones are anonymised (Anonymize: name, phone, email, addresses, notes, identities,
// activities, deals and timeline), and crm.contact.archived reason=erasure makes closer erase the conversations and
// shield withdraw the merchant's own network contribution. The erasure is refused with the reason while the shop
// still needs the person's details: an order that is not finished (the courier needs the address) or an invoice that
// is not settled (409 contact_in_use, the orders and invoices named). The reason the shop gives is audited; the
// contact's details never are. The ops action crm.anonymize_contact stays the operators' unconditional path.

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// EraseContactInput is POST /v1/crm/contacts/{id}/erase.
type EraseContactInput struct {
	// Reason is how the request reached the shop (a message, a call), at most 500 characters; optional.
	Reason string `json:"reason"`
}

// EraseBlocker is one thing that keeps a contact from being erased now.
type EraseBlocker struct {
	Kind   string    `json:"kind"` // open_order | unpaid_invoice
	ID     uuid.UUID `json:"id"`
	Number string    `json:"number"`
	Status string    `json:"status"`
}

// EraseContactResult is the answer: what was erased.
type EraseContactResult struct {
	ContactID     uuid.UUID   `json:"contact_id"`
	ErasedIDs     []uuid.UUID `json:"erased_ids"` // the contact and the tombstones merged into it
	AlreadyErased bool        `json:"already_erased"`
}

// openOrderStatuses are the order_facts statuses of an order the shop still works on.
var openOrderStatuses = []string{"draft", "pending_verification", "voice_confirming", "advance_required", "ready_for_dispatch", "dispatched"}

// maxEraseInvoiceChecks bounds the invoices asked about per erasure (the contact's most recent orders).
const maxEraseInvoiceChecks = 200

// EraseContact is the merchant-facing erasure: the blocking rule, then Anonymize, audited with the reason.
func (s *service) EraseContact(ctx context.Context, tenantID, id uuid.UUID, in EraseContactInput) (EraseContactResult, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return EraseContactResult{}, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if len(in.Reason) > 500 {
		return EraseContactResult{}, apperr.Invalid("reason too long", apperr.Field("reason", "too_long", "at most 500 characters"))
	}
	blockers, err := s.eraseBlockers(ctx, tenantID, id)
	if err != nil {
		return EraseContactResult{}, err
	}
	if len(blockers) > 0 {
		var orders, invoices int
		for _, b := range blockers {
			if b.Kind == "open_order" {
				orders++
			} else {
				invoices++
			}
		}
		return EraseContactResult{}, apperr.Conflict("contact_in_use",
			describeBlockers(orders, invoices)).WithMeta("blockers", blockers).WithMeta("open_orders", orders).WithMeta("unpaid_invoices", invoices)
	}
	out, err := s.Anonymize(ctx, tenantID, id)
	if err != nil {
		return EraseContactResult{}, err
	}
	res := EraseContactResult{ContactID: id}
	if ids, ok := out["erased_ids"].([]uuid.UUID); ok {
		res.ErasedIDs = ids
	}
	res.AlreadyErased, _ = out["already_erased"].(bool)
	if err := s.d.Audit.RecordStandalone(ctx, audit.Entry{TenantID: &tenantID, Action: "crm.contact.erased", Resource: "crm.contact", ResourceID: id.String(),
		After: map[string]any{"erased_ids": res.ErasedIDs, "already_erased": res.AlreadyErased, "reason": in.Reason}, At: s.now()}); err != nil {
		return res, err
	}
	return res, nil
}

func describeBlockers(orders, invoices int) string {
	var parts []string
	if orders > 0 {
		parts = append(parts, plural(orders, "order that is not finished yet", "orders that are not finished yet"))
	}
	if invoices > 0 {
		parts = append(parts, plural(invoices, "invoice that is not settled", "invoices that are not settled"))
	}
	return "this contact cannot be erased yet: " + strings.Join(parts, " and ") + "; finish or cancel them first"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return itoa(n) + " " + many
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// eraseBlockers lists the contact's orders still in flight (crm.order_facts, the projection of sales) and, through
// the invoicing port when one is present, its invoices with an amount due. The contact itself must exist (404).
func (s *service) eraseBlockers(ctx context.Context, tenantID, id uuid.UUID) ([]EraseBlocker, error) {
	var blockers []EraseBlocker
	var recent []uuid.UUID // the most recent orders, for the invoice check
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.contactByID(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if c.MergedIntoID != nil {
			return errContactInactive.WithMessage("contact %s was merged into %s; erase the surviving contact", id, *c.MergedIntoID)
		}
		rows, err := tx.Query(ctx, `SELECT id, number, status FROM crm.order_facts WHERE contact_id = $1 ORDER BY coalesce(placed_at, created_at) DESC, id LIMIT $2`,
			id, maxEraseInvoiceChecks)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var oid uuid.UUID
			var number, status string
			if err := rows.Scan(&oid, &number, &status); err != nil {
				return err
			}
			recent = append(recent, oid)
			for _, open := range openOrderStatuses {
				if status == open {
					blockers = append(blockers, EraseBlocker{Kind: "open_order", ID: oid, Number: number, Status: status})
					break
				}
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	inv, err := ports.Get[contracts.Invoicing](s.d.Ports)
	if err != nil {
		return blockers, nil // no books: nothing to settle
	}
	for _, oid := range recent {
		ref, err := inv.InvoiceForOrder(ctx, tenantID, oid)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		if (ref.Status == "posted" || ref.Status == "partially_paid") && ref.AmountDue.Minor > 0 {
			blockers = append(blockers, EraseBlocker{Kind: "unpaid_invoice", ID: ref.ID, Number: ref.Number, Status: ref.Status})
		}
	}
	return blockers, nil
}

// eraseContact is POST /v1/crm/contacts/{id}/erase.
func (m *Module) eraseContact(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in EraseContactInput
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	out, err := m.svc.EraseContact(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
