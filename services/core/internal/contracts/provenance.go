// Owned by Platform (the provenance rule shared by shield's network and the training-data programme, beta D5).
// Consumers must not edit; request changes from the owner.

package contracts

import "regexp"

// Provenance: where a record's content came from (D-746, D-1685; beta D5). Owletly's own surfaces are ProvenanceOwletly;
// anything that reached Owletly through another platform carries that platform's id. The column that stores it is
// called provenance, never source: closer.conversations.source already means how the chat was acquired (organic, ad,
// comment, ...).
//
// Two consumers read it, with one origin rule between them (OrderOrigin, the logic shield's network provenance used
// since P2v, 2026-12-07):
//
//   - shield's network (shield/provenance.go): an order imported from a connected platform channel never reaches the
//     cross-merchant network; an order taken on Owletly's surfaces (closer conversations, checkout links, live, POS,
//     manual and web orders) may, under the shopper notice (D-1686).
//   - the training-data programme (flag closer.training_opt_in): a record may train Owletly's own model only when its
//     provenance is ProvenanceOwletly and the workspace consented (TrainingConsentFor). The training rule is stricter
//     than the network's: data that came through Meta's messaging platforms (Messenger, Instagram, WhatsApp, live
//     comments) is that platform's data whoever answered it (Meta Platform Terms §3.a.v, WhatsApp Business terms §4.7,
//     privacy policy draft §6.3), and text written by a model Owletly does not run itself never trains one (CF-06).
//     So a conversation is first-party only in Owletly's own sandbox, and an order only when taken on a non-Meta
//     Owletly surface (web, checkout, POS, manual).

// ProvenanceOwletly is the provenance of content created on one of Owletly's own surfaces.
const ProvenanceOwletly = "owletly"

// Provenances of the platforms whose data never trains a model (D-746), as the training rule names them.
const (
	ProvenanceMeta     = "meta"     // Messenger, Instagram and Facebook live comments
	ProvenanceWhatsApp = "whatsapp" // the WhatsApp Business Platform
	ProvenanceUnknown  = "unknown"  // nothing says where it came from: treated as a platform's (fail closed)
	// provenanceModelPrefix marks text written by a model Owletly does not run itself ("model:anthropic").
	provenanceModelPrefix = "model:"
)

// Training consent of a record (the training_consent column; beta D5).
const (
	// TrainingNever: the record is not first-party (a platform's data, or of unknown origin) and can never be consented.
	TrainingNever = "never"
	// TrainingWithheld: first-party, written while the workspace had not opted in.
	TrainingWithheld = "withheld"
	// TrainingGranted: first-party, written while the workspace had opted in (closer.training_opt_in and the owner's
	// consent row in closer.training_consents). The export also needs the workspace to be opted in when it runs.
	TrainingGranted = "granted"
)

// OrderOrigin is where an order was taken: ProvenanceOwletly, or the platform id of the connected channel it was
// imported from (a marketplace order without its reference is "marketplace"). shield's network provenance is this.
func OrderOrigin(ch Channel, src OrderSource) string {
	if m := src.Marketplace; m != nil {
		if m.Platform == "" {
			return string(ChannelMarketplace)
		}
		return m.Platform
	}
	if ch == ChannelMarketplace { // a marketplace order without its reference: never Owletly's
		return string(ChannelMarketplace)
	}
	return ProvenanceOwletly
}

// ChannelPlatform is the platform a sales channel runs on for the training rule: Meta's messaging channels and live
// comments are Meta's (or WhatsApp's), every other channel is "" (Owletly's own surface, or decided by OrderOrigin).
func ChannelPlatform(ch Channel) string {
	switch ch {
	case ChannelMessenger, ChannelInstagram, ChannelLiveStream:
		return ProvenanceMeta
	case ChannelWhatsApp:
		return ProvenanceWhatsApp
	}
	return ""
}

// OrderProvenance is an order's training provenance: OrderOrigin, and an Owletly order taken in a Meta conversation or
// live session is that platform's (the cart and the details came through it).
func OrderProvenance(ch Channel, src OrderSource) string {
	if o := OrderOrigin(ch, src); o != ProvenanceOwletly {
		return o
	}
	if p := ChannelPlatform(ch); p != "" {
		return p
	}
	return ProvenanceOwletly
}

// ConversationProvenance is a closer conversation's provenance: Owletly's own sandbox ("Try the agent") is first-party
// when a signed-in person drives it (byPerson: the person types the customer's side); a sandbox an API key, an OAuth or
// MCP client or an agent drives is "model:api" (CF-06: Owletly cannot tell that text is not another model's), and so
// is everything in it. Every other conversation came through its messaging platform (byPerson does not matter).
func ConversationProvenance(channel string, sandbox, byPerson bool) string {
	if sandbox {
		if !byPerson {
			return WriterProvenance(WriterAPI)
		}
		return ProvenanceOwletly
	}
	if p := ChannelPlatform(Channel(channel)); p != "" {
		return p
	}
	return ProvenanceUnknown
}

// owletlyWriters are the writers Owletly runs itself: its templates, owletly-core's heuristics, closer's own fixed
// replies (provider "closer": an image or voice ask, out of stock, an order that failed, a changed price), the
// self-hosted models (owletly-brain's backend ids selfhosted, the base model on Owletly's server, and selfhosted_own,
// Owletly's own model: an open-weight base with an adapter trained only on consented first-party and synthetic data,
// D-1685), and people (a merchant's staff typing in the inbox or the sandbox, signed in as themselves).
var owletlyWriters = map[string]bool{"template": true, "core-template": true, "core-heuristic": true, "closer": true,
	"selfhosted": true, "selfhosted_own": true, "human": true}

// WriterAPI is the writer of text that no person and no writer Owletly runs wrote: an API key, an OAuth or MCP
// client (an outside AI assistant) or an agent principal sending a "human" message or editing a listing draft.
// WriterProvenance gives it "model:api": whatever wrote it, Owletly cannot tell it is not another model (CF-06).
const WriterAPI = "api"

// WriterProvenance is the provenance of model-written text: "" when Owletly wrote it itself (owletlyWriters; the
// record keeps the provenance of where it lives), else "model:<writer>" ("model:unknown" when the writer is not
// recorded). Text from a model Owletly does not run never trains one (CF-06).
func WriterProvenance(writer string) string {
	if owletlyWriters[writer] {
		return ""
	}
	if !writerID.MatchString(writer) {
		writer = "unknown"
	}
	return provenanceModelPrefix + writer
}

// writerID is a writer id as the provenance columns accept it (their CHECK: ^[a-z][a-z0-9_:.-]{0,60}$ after "model:").
var writerID = regexp.MustCompile(`^[a-z0-9_.-]{1,50}$`)

// MessageWriterProvenance is the provenance a closer message's writer gives it, "" when Owletly or a person wrote it:
// an AI reply's writer is its provider (WriterProvenance), and a "human" message no signed-in person sent (byPerson
// false: an API key, an OAuth or MCP client, an agent) is WriterAPI's. The customer's and the system's messages keep
// their conversation's.
func MessageWriterProvenance(sender, provider string, byPerson bool) string {
	switch {
	case sender == "ai":
		return WriterProvenance(provider)
	case sender == "human" && !byPerson:
		return WriterProvenance(WriterAPI)
	}
	return ""
}

// MessageProvenance is a closer message's provenance: its conversation's, unless its writer gives it another
// (MessageWriterProvenance).
func MessageProvenance(conversation, sender, provider string, byPerson bool) string {
	if w := MessageWriterProvenance(sender, provider, byPerson); w != "" {
		return w
	}
	return conversation
}

// EditedProvenance is a record's provenance after its text was edited: a person's edit keeps it, any other editor's
// (WriterAPI) makes a first-party record "model:api" (and so never consented); a platform's record keeps its platform.
func EditedProvenance(current string, byPerson bool) string {
	if byPerson || current != ProvenanceOwletly {
		return current
	}
	return WriterProvenance(WriterAPI)
}

// ListingDraftProvenance is an AI listing draft's provenance: the platform its product's facts were imported from
// (productPlatform, "" for a product Owletly's merchant keeps in Owletly), else the writer's (WriterProvenance).
func ListingDraftProvenance(productPlatform, writer string) string {
	if productPlatform != "" {
		return productPlatform
	}
	if w := WriterProvenance(writer); w != "" {
		return w
	}
	return ProvenanceOwletly
}

// TrainingConsentFor is the training consent a record gets when it is written: never unless it is first-party, then
// granted when the workspace has opted in (TrainingPolicy.TrainingOptIn), withheld otherwise.
func TrainingConsentFor(provenance string, optedIn bool) string {
	switch {
	case provenance != ProvenanceOwletly:
		return TrainingNever
	case optedIn:
		return TrainingGranted
	}
	return TrainingWithheld
}

// TrainingEligible reports whether a record may reach the training export: first-party and consented (D-746, D-1685).
func TrainingEligible(provenance, consent string) bool {
	return provenance == ProvenanceOwletly && consent == TrainingGranted
}
