package billing

import (
	"encoding/json"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"os"
	"path/filepath"
	"testing"
)

// The site footer and the Stripe invoice footer say the same thing: the templates here are the ones of
// brand/legal-entity.json, which apps/site renders (beta E15).
func TestLegalFooterMatchesTheSharedFile(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "brand", "legal-entity.json"))
	if os.IsNotExist(err) {
		t.Skip("brand/ not in this checkout")
	}
	must.NoErr(t, err)
	var shared struct {
		Brand             string `json:"brand"`
		LegalName         string `json:"legal_name"`
		FooterLine        string `json:"footer_line"`
		FooterLineWithout string `json:"footer_line_without_abn"`
	}
	must.NoErr(t, json.Unmarshal(b, &shared))
	if shared.FooterLine != legalFooterWithABN || shared.FooterLineWithout != legalFooterWithoutABN {
		t.Fatalf("brand/legal-entity.json templates %q / %q differ from the billing constants %q / %q",
			shared.FooterLine, shared.FooterLineWithout, legalFooterWithABN, legalFooterWithoutABN)
	}
	if shared.Brand != "Owletly" || shared.LegalName != "Lumetrix" {
		t.Fatalf("brand/legal-entity.json names %q / %q; D-1081 and D-1675 say Owletly / Lumetrix", shared.Brand, shared.LegalName)
	}
}

func TestLegalFooterLine(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  Settings
		want string
	}{
		"legal name and ABN":     {Settings{Issuer: IssuerSettings{LegalName: "Lumetrix Pty Ltd", ABN: "12 345 678 901"}}, "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."},
		"ABN entered unspaced":   {Settings{Issuer: IssuerSettings{LegalName: "Lumetrix Pty Ltd", ABN: "12345678901"}}, "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."},
		"no ABN yet":             {Settings{Issuer: IssuerSettings{LegalName: "Lumetrix"}}, "Owletly is a business name of Lumetrix."},
		"pre-ADR-0028 layer":     {Settings{IssuerIntl: Issuer{Entity: "Lumetrix"}}, "Owletly is a business name of Lumetrix."},
		"nothing recorded":       {Settings{}, ""},
		"odd length left as is":  {Settings{Issuer: IssuerSettings{LegalName: "Lumetrix", ABN: "123"}}, "Owletly is a business name of Lumetrix, ABN 123."},
		"whitespace around name": {Settings{Issuer: IssuerSettings{LegalName: "  Lumetrix  "}}, "Owletly is a business name of Lumetrix."},
	} {
		if got := tc.cfg.legalFooter(); got != tc.want {
			t.Errorf("%s: legalFooter() = %q, want %q", name, got, tc.want)
		}
	}
}
