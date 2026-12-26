package pilot

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The action catalogue (task C1, ADR-0030 §2): the CLOSED list of things the autopilot may ever do. "AI proposes, core
// disposes" (D-1681): a proposal names a catalogue code and its input, nothing else, and the executor (execute.go)
// turns it into exactly one call of an EXISTING command — the REST route a person's console uses, through the
// in-process router, as the workspace's agent principal — so the module guard, kill switches, RBAC, the branch
// scope, validation, idempotency and the module's own audit all apply. pilot never writes another module's schema.
//
// Each entry says which permission the command needs (the agent principal holds exactly the permissions of the
// actions an owner enabled), whether money leaves the merchant (money_out: the two-step rule of D-1681 applies above
// its threshold, task C7), whether a person can undo it, its default mode (every action ships off, D-1681) and the
// metered action the COMMAND itself may charge (D-1681: the autopilot adds no token of its own; a command's channel
// cost stays). The launch catalogue is the seven commands that already exist in core (beta plan C1); a new entry
// is a reviewed code change, never data.

// PilotActionVia is one of the via values: how an action executes below.
type PilotActionVia = string

// Via values: how an action executes.
const (
	ViaREST PilotActionVia = "rest" // one call of the module's REST route through the in-process router (every launch action)
)

// AmountFrom is one of the constants below.
type AmountFrom = string

// Amount sources of a money-out action (the amount task C3's limits and C7's two-step rule weigh).
const (
	AmountFromInput    AmountFrom = "input.amount_minor" // the input's amount_minor (required by the schema)
	AmountFromProposal AmountFrom = "proposal"           // the rule that proposes it computes it (a purchase order's total)
)

// twoStepThresholds are the money-out amounts (minor units, per currency) above which an action needs two steps and is
// never "act" (D-1681: Tk 5,000 "or the currency equivalent from the catalogue"): the shield advance cap scale, and the
// rate of connect's MCP confirm-above amounts (Tk 10,000 = US$100 = A$150). A currency without a row has a threshold of
// zero: every money-out amount in it needs two steps (fail closed).
var twoStepThresholds = map[string]int64{"BDT": 500000, "USD": 5000, "AUD": 7500}

// TwoStepThreshold is the two-step threshold of a currency in its minor units (ok false: none set, so zero).
func TwoStepThreshold(currency string) (int64, bool) {
	v, ok := twoStepThresholds[money.New(0, currency).Currency]
	return v, ok
}

// AboveTwoStep reports whether a money-out amount needs two steps: above its currency's threshold (D-1681).
func AboveTwoStep(a money.Amount) bool {
	th, _ := TwoStepThreshold(a.Currency)
	return a.Minor > th
}

// Action is one catalogue entry.
type Action struct {
	Code        string         `json:"code"` // <module>.<entity>.<verb>
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Module      string         `json:"module"` // the module that owns the command
	Via         PilotActionVia `json:"via"`
	Method      string         `json:"method" ts:"'PATCH' | 'POST' | 'PUT'"`
	// Path is the route, with {name} filled from the input field of that name (url-escaped); the other input fields
	// are the JSON body (none: no body).
	Path       string         `json:"path"`
	Permission string         `json:"permission"`
	Input      map[string]any `json:"input_schema"`
	MoneyOut   bool           `json:"money_out"`
	AmountFrom AmountFrom     `json:"amount_from,omitempty"` // money-out actions only
	Reversible bool           `json:"reversible"`
	Undo       string         `json:"undo,omitempty"` // how a person reverses it
	// DefaultMode is the mode a new policy starts in: off for every action (D-1681).
	DefaultMode PilotMode `json:"default_mode"`
	// TokenCode is the metered action (contracts.Action*) the command may charge itself; "" = none.
	TokenCode string `json:"token_code,omitempty" ts:"PilotTokenCode"`

	schema *jsonschemax.Schema
}

func uuidField(desc string) map[string]any {
	return map[string]any{"type": "string", "format": "uuid", "pattern": "^[0-9a-fA-F-]{36}$", "description": desc}
}

func text(minLen, maxLen int, desc string) map[string]any {
	return map[string]any{"type": "string", "minLength": minLen, "maxLength": maxLen, "description": desc}
}

func object(required []any, props map[string]any) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": props}
}

// catalogue is the launch catalogue, in the order the console lists it.
var catalogue = []*Action{
	{Code: "closer.conversation.reply", Title: "Reply in chat", Module: "closer", Method: http.MethodPost,
		Path: "/v1/closer/conversations/{conversation_id}/messages", Permission: "closer.conversation.manage",
		Description: "Sends a text reply in one inbox conversation through owlKEEPER's rules: Meta's 24-hour window (outside it a " +
			"free-text reply is refused), the channel account must be connected, and the reply counts as a person taking over " +
			"(the AI agent stops) unless keep_autopilot is set. A sent message cannot be taken back.",
		Input: object([]any{"conversation_id", "text"}, map[string]any{"conversation_id": uuidField("The conversation"),
			"text": text(1, 1000, "The reply"), "keep_autopilot": map[string]any{"type": "boolean"}})},
	{Code: "sales.order.confirm", Title: "Confirm an order", Module: "sales", Method: http.MethodPost,
		Path: "/v1/sales/orders/{order_id}/confirm", Permission: "sales.order.manage", Reversible: true,
		Undo: "POST /v1/sales/orders/{order_id}/cancel", TokenCode: contracts.ActionShieldFullCheck,
		Description: "Confirms a draft order: stock is reserved and the COD check of shield runs (which may hold it for a call or an " +
			"advance). A person can cancel it afterwards.",
		Input: object([]any{"order_id"}, map[string]any{"order_id": uuidField("The order"), "reason": text(0, 500, "Why (kept in the order's history)")})},
	{Code: "shield.order.hold", Title: "Hold an order for review", Module: "shield", Method: http.MethodPost,
		Path: "/v1/shield/orders/{order_id}/override", Permission: "shield.override", Reversible: true,
		Undo: `POST /v1/shield/orders/{order_id}/override {"decision":"auto_approve"}`, TokenCode: contracts.ActionConfirmationCall,
		Description: "Keeps an order in verification until the customer confirms it on a call (voice_confirm) or pays the advance " +
			"(advance_fee), through shield's review. Only an order still in verification can be held; a person can release it.",
		Input: object([]any{"order_id", "decision", "reason"}, map[string]any{"order_id": uuidField("The order"),
			"decision": map[string]any{"type": "string", "enum": []any{"voice_confirm", "advance_fee"}},
			"reason":   text(3, 500, "Why it is held (kept in the review history)")})},
	{Code: "shield.courier.book", Title: "Book a courier", Module: "shield", Method: http.MethodPost,
		Path: "/v1/shield/shipments", Permission: "shield.dispatch.manage", Reversible: true,
		Undo: "POST /v1/shield/shipments/{shipment_id}/cancel",
		Description: "Books the parcel of a confirmed order with the merchant's own courier account (the courier collects the COD " +
			"due). A person can cancel the booking before pick-up.",
		Input: object([]any{"order_id"}, map[string]any{"order_id": uuidField("The order"),
			"courier":      text(0, 40, "The courier (default: the workspace's default courier)"),
			"weight_grams": map[string]any{"type": "integer", "minimum": 1, "maximum": 50000},
			"note":         text(0, 500, "A note for the rider")})},
	{Code: "stock.purchase_order.send", Title: "Send a draft purchase order", Module: "stock", Method: http.MethodPost,
		Path: "/v1/stock/purchase-orders/{po_id}/send", Permission: "stock.purchase.manage", MoneyOut: true, AmountFrom: AmountFromProposal,
		Reversible: true, Undo: "POST /v1/stock/purchase-orders/{po_id}/cancel",
		Description: "Sends a draft purchase order to its supplier. It commits the merchant's money to the supplier (Owletly never " +
			"pays a supplier, NEW-32), so it is a money-out action weighed at the order's total. A person can cancel it before " +
			"the goods arrive.",
		Input: object([]any{"po_id"}, map[string]any{"po_id": uuidField("The draft purchase order")})},
	{Code: "connect.listing_draft.publish", Title: "Publish a listing draft", Module: "connect", Method: http.MethodPost,
		Path: "/v1/connect/listing-drafts/{draft_id}/publish", Permission: "connect.manage", Reversible: true,
		Undo: "PATCH /v1/connect/links/{link_id} {\"paused\":true}",
		Description: "Publishes an approved AI listing draft to its channel (title, description, images, every variant's price and " +
			"stock). Only a draft a person approved can be published; a person can pause the listing afterwards.",
		Input: object([]any{"draft_id"}, map[string]any{"draft_id": uuidField("The approved listing draft")})},
	{Code: "shield.advance.record_refund", Title: "Record a refund", Module: "shield", Method: http.MethodPost,
		Path: "/v1/shield/advance-payments/{advance_id}/record-refund", Permission: "shield.override", MoneyOut: true,
		AmountFrom: AmountFromInput,
		Description: "Records that the merchant refunded (part of) an advance from their own account, with the provider's " +
			"transaction id. It moves no money itself (D-587: Owletly never holds or sends buyer money) and cannot be undone.",
		Input: object([]any{"advance_id", "amount_minor", "reference", "reason"}, map[string]any{"advance_id": uuidField("The advance payment"),
			"amount_minor": map[string]any{"type": "integer", "minimum": 1, "description": "The amount refunded, in minor units"},
			"reference":    text(3, 100, "The refund's transaction id at the provider"),
			"reason":       text(3, 500, "Why")})},
}

var (
	byCode   = map[string]*Action{}
	pathVar  = regexp.MustCompile(`\{([a-z_]+)\}`)
	codeRe   = regexp.MustCompile(`^[a-z]+\.[a-z_]+\.[a-z_]+$`)
	tokenSet = map[string]bool{"": true, contracts.ActionAutoReply: true, contracts.ActionAIChat: true, contracts.ActionAIDraft: true,
		contracts.ActionConfirmationCall: true, contracts.ActionCallExtraMinute: true, contracts.ActionSMS: true, contracts.ActionSMSBranded: true,
		contracts.ActionWhatsAppUtility: true, contracts.ActionWhatsAppMarketing: true, contracts.ActionShieldFullCheck: true, contracts.ActionLiveSession: true}
)

func init() {
	for _, a := range catalogue {
		if err := a.check(); err != nil {
			panic("pilot: catalogue: " + err.Error())
		}
		if a.Via == "" {
			a.Via = ViaREST
		}
		if a.DefaultMode == "" {
			a.DefaultMode = ModeOff
		}
		a.schema = jsonschemax.MustCompile("pilot:"+a.Code, a.Input)
		byCode[a.Code] = a
	}
}

// check is the catalogue's static rules: a well-formed code, a REST route of the owning module whose path variables
// are required string inputs, a permission of that module, a known token code, and an amount source exactly for the
// money-out actions. The routes and permissions are checked against the registered modules by the catalogue test.
func (a *Action) check() error {
	switch {
	case !codeRe.MatchString(a.Code) || !strings.HasPrefix(a.Code, a.Module+"."):
		return fmt.Errorf("%s: the code must be <module>.<entity>.<verb> of its module", a.Code)
	case a.Via != "" && a.Via != ViaREST:
		return fmt.Errorf("%s: via %q (only rest)", a.Code, a.Via)
	case a.Method != http.MethodPost && a.Method != http.MethodPatch && a.Method != http.MethodPut:
		return fmt.Errorf("%s: a catalogue action changes something (POST, PATCH or PUT)", a.Code)
	case !strings.HasPrefix(a.Path, "/v1/"+a.Module+"/"):
		return fmt.Errorf("%s: the path must be a /v1/%s/ route", a.Code, a.Module)
	case !strings.HasPrefix(a.Permission, a.Module+"."):
		return fmt.Errorf("%s: the permission must be one of %s's", a.Code, a.Module)
	case strings.HasPrefix(a.Permission, ModuleID+"."):
		return fmt.Errorf("%s: an action never needs a pilot permission", a.Code)
	case !tokenSet[a.TokenCode]:
		return fmt.Errorf("%s: unknown token code %q", a.Code, a.TokenCode)
	case a.MoneyOut != (a.AmountFrom != ""):
		return fmt.Errorf("%s: money-out actions, and only they, name their amount source", a.Code)
	case a.Reversible != (a.Undo != ""):
		return fmt.Errorf("%s: a reversible action says how to undo it", a.Code)
	case a.DefaultMode != "" && a.DefaultMode != ModeOff:
		return fmt.Errorf("%s: every action ships off (D-1681)", a.Code)
	}
	req, _ := a.Input["required"].([]any)
	props, _ := a.Input["properties"].(map[string]any)
	for _, m := range pathVar.FindAllStringSubmatch(a.Path, -1) {
		if !containsAny(req, m[1]) || props[m[1]] == nil {
			return fmt.Errorf("%s: the path variable %s must be a required input", a.Code, m[1])
		}
	}
	if a.AmountFrom == AmountFromInput && !containsAny(req, "amount_minor") {
		return fmt.Errorf("%s: amount_minor must be a required input", a.Code)
	}
	return nil
}

func containsAny(list []any, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ActionByCode finds a catalogue entry.
func ActionByCode(code string) (*Action, bool) {
	a, ok := byCode[code]
	return a, ok
}

// PermissionsFor is the sorted, unique set of permissions the given actions need: exactly what the agent principal
// holds when they are the enabled ones. An unknown code is refused (400 unknown_action), never skipped.
func PermissionsFor(codes []string) ([]string, error) {
	seen := map[string]bool{}
	for _, c := range codes {
		a, ok := byCode[c]
		if !ok {
			return nil, errUnknownAction(c)
		}
		seen[a.Permission] = true
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

func errUnknownAction(code string) error {
	return apperr.BadRequest("unknown_action", "no catalogue action "+code+": the autopilot does only what the catalogue lists").
		WithMeta("action", code)
}

// request builds the call: the path with its variables filled and the body of the other input fields (nil: none).
func (a *Action) request(input map[string]any) (string, map[string]any, error) {
	if err := a.schema.Validate(input); err != nil {
		return "", nil, err
	}
	body := map[string]any{}
	for k, v := range input {
		body[k] = v
	}
	var bad error
	path := pathVar.ReplaceAllStringFunc(a.Path, func(m string) string {
		name := m[1 : len(m)-1]
		s, ok := input[name].(string)
		if !ok || s == "" {
			bad = apperr.Invalid("invalid input", apperr.Field(name, "required", name+" is required"))
		}
		delete(body, name)
		return url.PathEscape(s)
	})
	if bad != nil {
		return "", nil, bad
	}
	if len(body) == 0 {
		body = nil
	}
	return path, body, nil
}

// Amount is the amount a money-out action moves, as far as its input says (ok false: not money-out, or the proposal
// carries it).
func (a *Action) Amount(input map[string]any) (int64, bool) {
	if a.AmountFrom != AmountFromInput {
		return 0, false
	}
	switch v := input["amount_minor"].(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), v == float64(int64(v))
	}
	return 0, false
}
