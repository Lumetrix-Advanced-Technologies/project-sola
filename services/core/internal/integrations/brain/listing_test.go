package brain

import (
	"context"
	"encoding/json"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var panjabi = ListingProduct{Name: "Cotton Panjabi", NameBN: "সুতি পাঞ্জাবি", Description: "<p>Hand-stitched cotton panjabi.</p>",
	SKU: "PJ-12", Brand: "Aarong", Category: "Men > Panjabi",
	Attributes: map[string]string{"material": "Cotton", "color": "White", "supplier_offer": "x"},
	Variants:   []ListingVariant{{Label: "M", Attributes: map[string]string{"size": "M"}}, {Label: "L", Attributes: map[string]string{"size": "L"}}}}

func TestLocalListingsRespectLimits(t *testing.T) {
	long := panjabi
	long.Name = strings.Repeat("Handloom cotton panjabi ", 20)
	res := LocalListings(ListingRequest{Product: long, Channels: listingChannels(), Languages: []string{"en", "bn", "fr"}})
	if res.Provider != ProviderCoreTemplate || len(res.Drafts) != len(listingChannels())*2 {
		t.Fatalf("%d drafts by %s", len(res.Drafts), res.Provider)
	}
	for _, d := range res.Drafts {
		l, _ := ChannelLimits(d.Channel)
		if n := utf8.RuneCountInString(d.Title); n == 0 || n > l.Title {
			t.Fatalf("%s/%s title %d", d.Channel, d.Language, n)
		}
		if len(d.Bullets) > l.Bullets || utf8.RuneCountInString(d.Description) > l.Description {
			t.Fatalf("%s/%s over limits", d.Channel, d.Language)
		}
		if _, leaked := d.Attributes["supplier_offer"]; leaked {
			t.Fatal("internal attribute in a draft")
		}
	}
	en := LocalListings(ListingRequest{Product: panjabi, Channels: []string{"shopify"}, Languages: []string{"en"}}).Drafts[0]
	if en.Title != "Aarong Cotton Panjabi - White, Cotton" || en.Description != "Hand-stitched cotton panjabi." ||
		!contains(en.Bullets, "Material: Cotton") || !contains(en.Bullets, "Available sizes: M, L") {
		t.Fatalf("en draft %+v", en)
	}
	bn := LocalListings(ListingRequest{Product: panjabi, Channels: []string{"daraz"}, Languages: []string{"bn"}}).Drafts[0]
	if !strings.Contains(bn.Title, "সুতি পাঞ্জাবি") || !contains(bn.Bullets, "উপাদান: Cotton") || len(bn.Warnings) == 0 {
		t.Fatalf("bn draft %+v", bn)
	}
	if got := Clip("one two three four", 9); got != "one two" {
		t.Fatalf("clip %q", got)
	}
}

func TestWriteListingsCallsBrainAndSanitises(t *testing.T) {
	var got ListingRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/listing/write" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_ = json.NewEncoder(w).Encode(ListingResult{Provider: "anthropic", Model: "claude-x", Drafts: []ListingDraft{
			{Channel: "google_merchant", Language: "en", Title: strings.Repeat("t", 400), Bullets: []string{"a", "b", "c", "d", "e", "f", "g"}, Description: "ok"},
			{Channel: "ebay", Language: "en", Title: "not asked"},
			{Channel: "google_merchant", Language: "fr", Title: "not asked"},
		}})
	}))
	defer srv.Close()
	c := New(srv.URL, 0, nil)
	res, err := c.WriteListings(context.Background(), ListingRequest{Product: panjabi, Channels: []string{"google_merchant"}, Languages: []string{"en"}})
	must.NoErr(t, err)
	if got.Product.SKU != "PJ-12" || res.Provider != "anthropic" || len(res.Drafts) != 1 {
		t.Fatalf("request %+v result %+v", got, res)
	}
	d := res.Drafts[0]
	if utf8.RuneCountInString(d.Title) > 150 || len(d.Bullets) != 6 {
		t.Fatalf("not clipped to Google's limits: %d %d", utf8.RuneCountInString(d.Title), len(d.Bullets))
	}
}

func TestWriteListingsFallsBackLocally(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()
	for _, base := range []string{srv.URL, ""} {
		res, err := New(base, 0, nil).WriteListings(context.Background(), ListingRequest{Product: panjabi, Channels: []string{"amazon"}, Languages: []string{"en"}})
		if err != nil || res.Provider != ProviderCoreTemplate || len(res.Drafts) != 1 || res.FallbackReason == "" {
			t.Fatalf("fallback %q: %+v %v", base, res, err)
		}
		if strings.ContainsAny(res.Drafts[0].Title, "!$?{}^") {
			t.Fatal("amazon title keeps forbidden characters")
		}
	}
}

// ListingLLM reads owletly-brain's /readyz (cached a minute); without a brain, or with "llm": "none", it is false.
func TestListingLLMProbe(t *testing.T) {
	llm := "anthropic"
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/readyz" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ready","embedder":"x","llm":"` + llm + `"}`))
	}))
	defer srv.Close()
	c := New(srv.URL, time.Second, nil)
	if !c.ListingLLM(context.Background()) || !c.ListingLLM(context.Background()) || hits != 1 {
		t.Fatalf("llm on: hits %d", hits)
	}
	llm = "none"
	if New(srv.URL, time.Second, nil).ListingLLM(context.Background()) {
		t.Fatal(`"none" is no LLM`)
	}
	if New("", time.Second, nil).ListingLLM(context.Background()) || New("http://127.0.0.1:1", time.Second, nil).ListingLLM(context.Background()) {
		t.Fatal("no brain is no LLM")
	}
}

// listingChannels lists the channels the writer supports (sorted).
func listingChannels() []string {
	out := make([]string, 0, len(channelLimits))
	for k := range channelLimits {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
