package commerce

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/money"
)

// Amazon payouts from the Finances API v0 (see amazon.go). A financial event group is one settlement period; a
// CLOSED group is final and becomes one Payout: Net is the group's OriginalTotal (what Amazon disbursed or
// charged), Gross the item charges of the shipment events net of the tax Amazon withheld as marketplace facilitator,
// Fees every Amazon fee, Refunds the money returned to buyers (net of that tax given back), and Adjustments the
// remainder (promotions, reserves, reimbursements, …) so
// that Net = Gross − Fees − Shipping − Refunds + Adjustments holds exactly. Open groups are not returned: connect
// records a payout once, so only final amounts may reach it.

// amzCurrency is the Finances v0 Currency (CurrencyAmount is a JSON number).
type amzCurrency struct {
	CurrencyCode   string      `json:"CurrencyCode"`
	CurrencyAmount json.Number `json:"CurrencyAmount"`
}

func (c *amzCurrency) minor(cur string) int64 {
	if c == nil {
		return 0
	}
	code := c.CurrencyCode
	if code == "" {
		code = cur
	}
	v, _ := lvMinor(string(c.CurrencyAmount), code)
	return v
}

type amzCharge struct {
	ChargeType   string      `json:"ChargeType"`
	ChargeAmount amzCurrency `json:"ChargeAmount"`
}

type amzFee struct {
	FeeType   string      `json:"FeeType"`
	FeeAmount amzCurrency `json:"FeeAmount"`
}

type amzShipmentItem struct {
	SellerSKU                string      `json:"SellerSKU"`
	ItemChargeList           []amzCharge `json:"ItemChargeList"`
	ItemChargeAdjustmentList []amzCharge `json:"ItemChargeAdjustmentList"`
	ItemFeeList              []amzFee    `json:"ItemFeeList"`
	ItemFeeAdjustmentList    []amzFee    `json:"ItemFeeAdjustmentList"`
	// ItemTaxWithheldList is the tax Amazon collected in the charges and keeps to remit it (marketplace facilitator):
	// negative on a shipment, positive on a refund (Amazon gives it back).
	ItemTaxWithheldList []amzTaxWithheld `json:"ItemTaxWithheldList"`
}

// amzTaxWithheld is a Finances v0 TaxWithheldComponent.
type amzTaxWithheld struct {
	TaxCollectionModel string      `json:"TaxCollectionModel"`
	TaxesWithheld      []amzCharge `json:"TaxesWithheld"`
}

// amzWithheld sums the tax Amazon withheld (signed as Amazon reports it).
func amzWithheld(list []amzTaxWithheld, cur string) int64 {
	t := int64(0)
	for _, w := range list {
		for _, ch := range w.TaxesWithheld {
			t += ch.ChargeAmount.minor(cur)
		}
	}
	return t
}

type amzShipmentEvent struct {
	AmazonOrderID              string            `json:"AmazonOrderId"`
	PostedDate                 string            `json:"PostedDate"`
	ShipmentFeeList            []amzFee          `json:"ShipmentFeeList"`
	ShipmentFeeAdjustmentList  []amzFee          `json:"ShipmentFeeAdjustmentList"`
	OrderFeeList               []amzFee          `json:"OrderFeeList"`
	OrderFeeAdjustmentList     []amzFee          `json:"OrderFeeAdjustmentList"`
	ShipmentItemList           []amzShipmentItem `json:"ShipmentItemList"`
	ShipmentItemAdjustmentList []amzShipmentItem `json:"ShipmentItemAdjustmentList"`
}

type amzFinancialEvents struct {
	ShipmentEventList   []amzShipmentEvent `json:"ShipmentEventList"`
	RefundEventList     []amzShipmentEvent `json:"RefundEventList"`
	ServiceFeeEventList []struct {
		AmazonOrderID string   `json:"AmazonOrderId"`
		FeeReason     string   `json:"FeeReason"`
		FeeList       []amzFee `json:"FeeList"`
	} `json:"ServiceFeeEventList"`
}

type amzEventGroup struct {
	FinancialEventGroupID    string       `json:"FinancialEventGroupId"`
	ProcessingStatus         string       `json:"ProcessingStatus"`
	FundTransferStatus       string       `json:"FundTransferStatus"`
	OriginalTotal            *amzCurrency `json:"OriginalTotal"`
	FundTransferDate         string       `json:"FundTransferDate"`
	FinancialEventGroupStart string       `json:"FinancialEventGroupStart"`
	FinancialEventGroupEnd   string       `json:"FinancialEventGroupEnd"`
}

// amzPayoutStatus maps FundTransferStatus of a closed group.
func amzPayoutStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "succeeded", "successful", "transferred":
		return PayoutPaidOut
	case "failed":
		return PayoutFailed
	case "":
		return PayoutScheduled
	}
	return PayoutInTransit // Processing, Initiated, Unknown, …
}

// amzPayoutCursor: the FinancialEventGroupStartedAfter window start, the NextToken inside it, and the earliest
// start of a group still open in this scan (the next window must include it until it closes).
type amzPayoutCursor struct {
	After    string `json:"a"`
	Token    string `json:"t,omitempty"`
	OpenFrom string `json:"o,omitempty"`
	Max      string `json:"m,omitempty"`
}

// ListPayouts returns the closed settlement groups (first sync: 90 days back), each with its fee lines.
func (p *amzProvider) ListPayouts(ctx context.Context, q PayoutQuery) (Page[Payout], error) {
	var c amzPayoutCursor
	if err := lvDecodeCursor(q.Cursor, &c); err != nil {
		return Page[Payout]{}, err
	}
	if lvTime(c.After).IsZero() {
		c = amzPayoutCursor{After: p.http.now().Add(-amzPayoutWindow).Format(time.RFC3339)}
	}
	params := url.Values{"FinancialEventGroupStartedAfter": {c.After}, "MaxResultsPerPage": {strconv.Itoa(lvLimit(q.Limit, 50, 100))}}
	if c.Token != "" {
		params.Set("NextToken", c.Token)
	}
	var resp struct {
		Payload struct {
			NextToken               string          `json:"NextToken"`
			FinancialEventGroupList []amzEventGroup `json:"FinancialEventGroupList"`
		} `json:"payload"`
	}
	if err := p.call(ctx, http.MethodGet, "/finances/v0/financialEventGroups", params, nil, &resp); err != nil {
		return Page[Payout]{}, err
	}
	openFrom, maxStart := lvTime(c.OpenFrom), lvTime(c.Max)
	out := Page[Payout]{}
	for _, g := range resp.Payload.FinancialEventGroupList {
		start := lvTime(g.FinancialEventGroupStart)
		if start.After(maxStart) {
			maxStart = start
		}
		if !strings.EqualFold(g.ProcessingStatus, "Closed") {
			if !start.IsZero() && (openFrom.IsZero() || start.Before(openFrom)) {
				openFrom = start
			}
			continue
		}
		po, err := p.payout(ctx, g)
		if err != nil {
			return Page[Payout]{}, err
		}
		out.Items = append(out.Items, po)
	}
	next := amzPayoutCursor{After: c.After}
	if !openFrom.IsZero() {
		next.OpenFrom = openFrom.Format(time.RFC3339)
	}
	if !maxStart.IsZero() {
		next.Max = maxStart.Format(time.RFC3339)
	}
	if resp.Payload.NextToken != "" {
		next.Token = resp.Payload.NextToken
		out.HasMore = true
	} else {
		// next window: from the oldest group still open, else just after the newest group seen
		start := lvTime(c.After)
		switch {
		case !openFrom.IsZero():
			start = openFrom
		case maxStart.After(start):
			start = maxStart.Add(time.Second)
		}
		next = amzPayoutCursor{After: start.Format(time.RFC3339)}
	}
	out.Next = lvEncodeCursor(next)
	return out, nil
}

// payout reads a closed group's events and builds the payout with its lines.
func (p *amzProvider) payout(ctx context.Context, g amzEventGroup) (Payout, error) {
	cur := p.primary.Currency
	if g.OriginalTotal != nil && g.OriginalTotal.CurrencyCode != "" {
		cur = strings.ToUpper(g.OriginalTotal.CurrencyCode)
	}
	type acc struct{ sale, fee, shipping, refund int64 }
	byOrder := map[string]*acc{}
	get := func(id string) *acc {
		if byOrder[id] == nil {
			byOrder[id] = &acc{}
		}
		return byOrder[id]
	}
	addFees := func(a *acc, fees []amzFee) {
		for _, f := range fees {
			v := f.FeeAmount.minor(cur) // fees are negative (charged), adjustments positive (returned)
			if strings.Contains(strings.ToLower(f.FeeType), "shipping") && !strings.Contains(strings.ToLower(f.FeeType), "fba") {
				a.shipping -= v
			} else {
				a.fee -= v
			}
		}
	}
	token := ""
	for page := 0; page < 50; page++ {
		params := url.Values{"MaxResultsPerPage": {"100"}}
		if token != "" {
			params.Set("NextToken", token)
		}
		var resp struct {
			Payload struct {
				NextToken       string             `json:"NextToken"`
				FinancialEvents amzFinancialEvents `json:"FinancialEvents"`
			} `json:"payload"`
		}
		if err := p.call(ctx, http.MethodGet, "/finances/v0/financialEventGroups/"+url.PathEscape(g.FinancialEventGroupID)+"/financialEvents",
			params, nil, &resp); err != nil {
			return Payout{}, err
		}
		ev := resp.Payload.FinancialEvents
		for _, se := range ev.ShipmentEventList {
			a := get(se.AmazonOrderID)
			for _, it := range se.ShipmentItemList {
				for _, ch := range it.ItemChargeList {
					a.sale += ch.ChargeAmount.minor(cur)
				}
				// marketplace-facilitator tax is in the charges and withheld again: it was never the seller's, so the
				// sale is net of it (the order was imported without it, ExternalOrder.RemitTax). 2026-12-05 review: it
				// landed in the adjustments and was expensed (Dr misc) on top of the output tax booked at import.
				a.sale += amzWithheld(it.ItemTaxWithheldList, cur)
				addFees(a, it.ItemFeeList)
			}
			addFees(a, se.ShipmentFeeList)
			addFees(a, se.OrderFeeList)
		}
		for _, re := range ev.RefundEventList {
			a := get(re.AmazonOrderID)
			for _, it := range re.ShipmentItemAdjustmentList {
				for _, ch := range it.ItemChargeAdjustmentList {
					a.refund -= ch.ChargeAmount.minor(cur) // charge adjustments are negative: money back to the buyer
				}
				a.refund -= amzWithheld(it.ItemTaxWithheldList, cur) // the remitted tax Amazon gives back was never the seller's
				addFees(a, it.ItemFeeAdjustmentList)                 // commission returned on a refund lowers the fees
			}
			addFees(a, re.ShipmentFeeAdjustmentList)
			addFees(a, re.OrderFeeAdjustmentList)
		}
		for _, sf := range ev.ServiceFeeEventList {
			addFees(get(sf.AmazonOrderID), sf.FeeList)
		}
		if resp.Payload.NextToken == "" {
			break
		}
		token = resp.Payload.NextToken
	}
	po := Payout{ExternalID: g.FinancialEventGroupID, Status: amzPayoutStatus(g.FundTransferStatus), Currency: cur,
		PeriodStart: lvTimePtr(g.FinancialEventGroupStart), PeriodEnd: lvTimePtr(g.FinancialEventGroupEnd), PaidAt: lvTimePtr(g.FundTransferDate)}
	if po.PaidAt == nil {
		po.PaidAt = po.PeriodEnd
	}
	ids := make([]string, 0, len(byOrder))
	for id := range byOrder {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var gross, fees, shipping, refunds int64
	m := func(v int64) money.Amount { return money.New(v, cur) }
	for _, id := range ids {
		a := byOrder[id]
		gross += a.sale
		fees += a.fee
		shipping += a.shipping
		refunds += a.refund
		if a.sale != 0 {
			po.Lines = append(po.Lines, PayoutLine{Type: PayoutSale, ExternalOrderID: id, Amount: m(a.sale), Description: "Amazon order charges"})
		}
		if a.fee != 0 {
			po.Lines = append(po.Lines, PayoutLine{Type: PayoutFee, ExternalOrderID: id, Amount: m(-a.fee), Description: "Amazon fees"})
		}
		if a.shipping != 0 {
			po.Lines = append(po.Lines, PayoutLine{Type: PayoutShipping, ExternalOrderID: id, Amount: m(-a.shipping), Description: "Amazon shipping fees"})
		}
		if a.refund != 0 {
			po.Lines = append(po.Lines, PayoutLine{Type: PayoutRefund, ExternalOrderID: id, Amount: m(-a.refund), Description: "refunded to the buyer"})
		}
	}
	// every magnitude stays non-negative; what does not fit a bucket lands in the adjustments (computed below)
	gross, fees, shipping, refunds = max(gross, 0), max(fees, 0), max(shipping, 0), max(refunds, 0)
	net := g.OriginalTotal.minor(cur)
	adj := net - (gross - fees - shipping - refunds)
	po.Gross, po.Fees, po.Shipping, po.Refunds, po.Adjustments, po.Net = m(gross), m(fees), m(shipping), m(refunds), m(adj), m(net)
	if adj != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutAdjustment, Amount: m(adj),
			Description: "other Amazon activity (promotions, reserves, reimbursements)"})
	}
	return po, nil
}
