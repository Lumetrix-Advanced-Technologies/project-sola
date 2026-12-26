package contracts

import "testing"

// One origin rule (OrderOrigin) for shield's network and the training programme; the training rule adds that Meta's
// channels are Meta's (D-746) and a model Owletly does not run never writes training data (CF-06).
func TestProvenanceRules(t *testing.T) {
	shopify := OrderSource{Marketplace: &MarketplaceRef{Platform: "shopify"}}
	for _, c := range []struct {
		ch           Channel
		src          OrderSource
		origin, prov string
	}{
		{ChannelWeb, OrderSource{}, ProvenanceOwletly, ProvenanceOwletly},
		{ChannelPOS, OrderSource{}, ProvenanceOwletly, ProvenanceOwletly},
		{ChannelManual, OrderSource{}, ProvenanceOwletly, ProvenanceOwletly},
		{ChannelMessenger, OrderSource{ConversationID: "c"}, ProvenanceOwletly, ProvenanceMeta},
		{ChannelInstagram, OrderSource{}, ProvenanceOwletly, ProvenanceMeta},
		{ChannelLiveStream, OrderSource{}, ProvenanceOwletly, ProvenanceMeta},
		{ChannelWhatsApp, OrderSource{}, ProvenanceOwletly, ProvenanceWhatsApp},
		{ChannelMarketplace, shopify, "shopify", "shopify"},
		{ChannelMarketplace, OrderSource{}, "marketplace", "marketplace"},
		{ChannelMarketplace, OrderSource{Marketplace: &MarketplaceRef{}}, "marketplace", "marketplace"},
		{ChannelWeb, OrderSource{Marketplace: &MarketplaceRef{Platform: "woocommerce"}}, "woocommerce", "woocommerce"},
	} {
		if got := OrderOrigin(c.ch, c.src); got != c.origin {
			t.Errorf("OrderOrigin(%s, %+v) = %q, want %q", c.ch, c.src, got, c.origin)
		}
		if got := OrderProvenance(c.ch, c.src); got != c.prov {
			t.Errorf("OrderProvenance(%s, %+v) = %q, want %q", c.ch, c.src, got, c.prov)
		}
	}
	for _, c := range []struct {
		channel  string
		sandbox  bool
		byPerson bool
		want     string
	}{
		{"messenger", true, true, ProvenanceOwletly}, {"messenger", true, false, "model:api"}, {"whatsapp", true, false, "model:api"},
		{"messenger", false, true, ProvenanceMeta}, {"messenger", false, false, ProvenanceMeta}, {"instagram", false, false, ProvenanceMeta},
		{"whatsapp", false, false, ProvenanceWhatsApp}, {"telegram", false, true, ProvenanceUnknown},
	} {
		if got := ConversationProvenance(c.channel, c.sandbox, c.byPerson); got != c.want {
			t.Errorf("ConversationProvenance(%s, %v, %v) = %q, want %q", c.channel, c.sandbox, c.byPerson, got, c.want)
		}
		if c.sandbox && !c.byPerson && TrainingConsentFor(c.want, true) != TrainingNever {
			t.Errorf("an API-driven sandbox (%s) can be consented", c.channel)
		}
	}
	for _, c := range []struct {
		conv, sender, provider string
		byPerson               bool
		want                   string
	}{
		{ProvenanceOwletly, "ai", "selfhosted", false, ProvenanceOwletly},
		// Owletly's own model (selfhosted_own) runs on Owletly's server and learned only from consented and synthetic data
		{ProvenanceOwletly, "ai", "selfhosted_own", false, ProvenanceOwletly},
		{ProvenanceMeta, "ai", "selfhosted_own", false, ProvenanceMeta},
		{ProvenanceOwletly, "ai", "template", false, ProvenanceOwletly},
		// closer's own fixed replies (an image ask, out of stock, ...) are Owletly's, not another model's
		{ProvenanceOwletly, "ai", "closer", false, ProvenanceOwletly},
		{ProvenanceOwletly, "ai", "anthropic", false, "model:anthropic"},
		{ProvenanceOwletly, "ai", "", false, "model:unknown"},
		{ProvenanceOwletly, "customer", "simulator", false, ProvenanceOwletly},
		{ProvenanceMeta, "ai", "template", false, ProvenanceMeta},
		// a person typing in the sandbox is first-party; an API key or an MCP client "typing" is not (CF-06)
		{ProvenanceOwletly, "human", "human", true, ProvenanceOwletly},
		{ProvenanceOwletly, "human", "human", false, "model:api"},
		{ProvenanceOwletly, "system", "closer", false, ProvenanceOwletly},
	} {
		// a message's provenance is its writer's, else its conversation's (closer's store.insertMessage)
		got := MessageWriterProvenance(c.sender, c.provider, c.byPerson)
		if got == "" {
			got = c.conv
		}
		if got != c.want {
			t.Errorf("message provenance (%q, %q, %q, %v) = %q, want %q", c.conv, c.sender, c.provider, c.byPerson, got, c.want)
		}
	}
	if EditedProvenance(ProvenanceOwletly, true) != ProvenanceOwletly || EditedProvenance(ProvenanceOwletly, false) != "model:api" ||
		EditedProvenance("shopify", false) != "shopify" || EditedProvenance("model:gemini", true) != "model:gemini" {
		t.Error("EditedProvenance")
	}
	if WriterProvenance("closer") != "" || WriterProvenance(WriterAPI) != "model:api" {
		t.Error("WriterProvenance")
	}
	if ListingDraftProvenance("shopify", "template") != "shopify" || ListingDraftProvenance("", "core-template") != ProvenanceOwletly ||
		ListingDraftProvenance("", "gemini") != "model:gemini" {
		t.Error("ListingDraftProvenance")
	}
}

// A record that is not first-party never carries consent, whatever the workspace says (D-746).
func TestTrainingConsent(t *testing.T) {
	for _, c := range []struct {
		prov string
		in   bool
		want string
	}{
		{ProvenanceOwletly, true, TrainingGranted}, {ProvenanceOwletly, false, TrainingWithheld},
		{"shopify", true, TrainingNever}, {ProvenanceMeta, true, TrainingNever}, {"model:anthropic", true, TrainingNever},
		{ProvenanceUnknown, true, TrainingNever}, {"", true, TrainingNever},
	} {
		if got := TrainingConsentFor(c.prov, c.in); got != c.want {
			t.Errorf("TrainingConsentFor(%q, %v) = %q, want %q", c.prov, c.in, got, c.want)
		}
	}
	if !TrainingEligible(ProvenanceOwletly, TrainingGranted) || TrainingEligible(ProvenanceOwletly, TrainingWithheld) ||
		TrainingEligible("shopify", TrainingGranted) {
		t.Error("TrainingEligible")
	}
}
