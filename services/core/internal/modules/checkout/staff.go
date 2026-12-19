package checkout

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

func minutes(n int) time.Duration { return time.Duration(n) * time.Minute }

// checkReferences validates what a staff-created link points at: the products exist and are active, the
// draft order exists and is still a draft, the contact exists. The port path (other modules) skips this on
// purpose: those callers are trusted and live links must issue in milliseconds.
func (s *service) checkReferences(ctx context.Context, tenantID uuid.UUID, purpose string, in CreateLinkRequest) error {
	if in.ContactID != nil {
		if crm, ok := s.contacts(); ok {
			if _, err := crm.GetContact(ctx, tenantID, *in.ContactID); err != nil {
				if apperr.IsNotFound(err) {
					return apperr.Invalid("invalid link", apperr.Field("contact_id", "not_found", "contact not found"))
				}
				return err
			}
		}
	}
	if len(in.Cart) > 0 {
		cat, err := s.catalog()
		if err != nil {
			return err
		}
		for i, l := range in.Cart {
			f := fmt.Sprintf("cart[%d].product_id", i)
			p, err := cat.GetProduct(ctx, tenantID, l.ProductID)
			if err != nil {
				if apperr.IsNotFound(err) {
					return apperr.Invalid("invalid cart", apperr.Field(f, "not_found", "product not found"))
				}
				return err
			}
			if !p.Active {
				return apperr.Invalid("invalid cart", apperr.Field(f, "inactive", "this product is not for sale"))
			}
		}
	}
	if in.OrderID != nil {
		orders, err := s.orders()
		if err != nil {
			return err
		}
		o, err := orders.GetOrder(ctx, tenantID, *in.OrderID)
		if err != nil {
			if apperr.IsNotFound(err) {
				return apperr.Invalid("invalid link", apperr.Field("order_id", "not_found", "order not found"))
			}
			return err
		}
		if purpose == PurposeCheckout && o.Status != contracts.StatusDraft {
			return apperr.Unprocessable("order_not_draft", "only a draft order can be sent for confirmation")
		}
		if purpose == PurposeCheckout && o.Customer.Phone == "" && s.pack(ctx, tenantID).UsesDistricts() {
			return errOrderPhoneMissing // the link cannot add one (see baseLines); optional outside Bangladesh (BUG-0490)
		}
	}
	return nil
}
