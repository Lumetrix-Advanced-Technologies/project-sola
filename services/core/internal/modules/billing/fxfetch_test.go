package billing

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

const rbaSample = "\ufeffF11.1  EXCHANGE RATES\n" +
	"Title,A$1=USD,Trade-weighted Index May 1970 = 100,A$1=CNY\n" +
	"Description,AUD/USD Exchange Rate,Australian Dollar Trade-weighted Index,AUD/CNY Exchange Rate\n" +
	"Units,USD,Index,CNY\n" +
	"Series ID,FXRUSD,FXRTWI,FXRCR\n" +
	"27-Nov-2026,0.6512,61.40,4.6994\n" +
	"30-Nov-2026,0.6534,61.50,4.6906\n" +
	"01-Dec-2026,0.6601,61.50,4.6916\n"

func TestParseRBAMonthEnd(t *testing.T) {
	r, err := parseRBA([]byte(rbaSample), time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC))
	must.NoErr(t, err)
	if r.Rate.String() != "0.6534" || r.AsOf.Format(time.DateOnly) != "2026-11-30" || r.Source != srcRBA {
		t.Fatalf("month-end AUD/USD %+v", r)
	}
	// a day with no publication takes the last one before it (a weekend month end)
	r, err = parseRBA([]byte(rbaSample), time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC))
	if err != nil || r.AsOf.Format(time.DateOnly) != "2026-11-27" {
		t.Fatalf("weekend %+v %v", r, err)
	}
	if _, err := parseRBA([]byte("Title,A$1=EUR\n01-Dec-2026,0.6\n"), time.Now()); apperr.From(err).Code != "fx_source_changed" {
		t.Fatalf("format change not detected: %v", err)
	}
	if _, err := parseRBA([]byte(rbaSample), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); apperr.From(err).Code != "fx_rate_missing" {
		t.Fatalf("no rate before the day: %v", err)
	}
}

const bbSample = `<html><body><h3>FX Rate Sheet effective for 30/11/2026</h3>
<table><tr><th>Currency</th><th>Bid Rate</th><th>Ask Rate</th><th>WAR</th></tr>
<tr><td> USD </td><td>122.4000</td><td>122.6000</td><td>122.5000</td></tr>
<tr><td>EUR</td><td>134.8920</td><td>135.0918</td></tr></table></body></html>`

func TestParseBangladeshBank(t *testing.T) {
	r, err := parseBangladeshBank([]byte(bbSample), time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC))
	must.NoErr(t, err)
	if r.Rate.String() != "122.5" || r.AsOf.Format(time.DateOnly) != "2026-11-30" || r.Detail["war"] != "122.5000" {
		t.Fatalf("USD/BDT WAR %+v", r)
	}
	if _, err := parseBangladeshBank([]byte(bbSample), time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)); apperr.From(err).Code != "fx_rate_missing" {
		t.Fatalf("a sheet dated after the day must not be the month's rate: %v", err)
	}
	if _, err := parseBangladeshBank([]byte("<html>nothing</html>"), time.Now()); apperr.From(err).Code != "fx_source_changed" {
		t.Fatalf("format change not detected: %v", err)
	}
}

func TestCrossRate(t *testing.T) {
	aud, _ := parseFXRate("0.6534")
	bdt, _ := parseFXRate("122.5")
	if got := mulRates(aud, bdt).String(); got != "80.0415" {
		t.Fatalf("AUD/BDT %s", got)
	}
}

func TestMonthBounds(t *testing.T) {
	loc, _ := time.LoadLocation("Australia/Sydney")
	start, next, err := monthBounds("2026-11", loc)
	if err != nil || start.Format(time.RFC3339) != "2026-11-01T00:00:00+11:00" || !next.Equal(start.AddDate(0, 1, 0)) {
		t.Fatalf("%v %v %v", start, next, err)
	}
	if _, _, err := monthBounds("2026-13", loc); err == nil {
		t.Fatal("bad month accepted")
	}
}
