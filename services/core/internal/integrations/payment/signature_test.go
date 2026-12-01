package payment

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTimestampedSignatures(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	body := []byte(`{"id":"evt_1","type":"payment_intent.succeeded"}`)
	secret := "whsec_test_secret"
	hdr := SignTimestamped(secret, now, body)
	if !strings.HasPrefix(hdr, "t="+strconv.FormatInt(now.Unix(), 10)+",v1=") {
		t.Fatalf("header %q", hdr)
	}
	if at, err := VerifyTimestamped(hdr, body, []string{secret}, 0, now.Add(299*time.Second)); err != nil || !at.Equal(now) {
		t.Fatalf("valid: %v %v", at, err)
	}

	cases := []struct {
		name    string
		header  string
		body    []byte
		secrets []string
		now     time.Time
		want    error
	}{
		{"forged body", hdr, []byte(`{"id":"evt_1","type":"payment_intent.succeeded","x":1}`), []string{secret}, now, ErrInvalidSignature},
		{"wrong secret", hdr, body, []string{"whsec_other"}, now, ErrInvalidSignature},
		{"no secrets", hdr, body, nil, now, ErrInvalidSignature},
		{"empty secret", hdr, body, []string{""}, now, ErrInvalidSignature},
		{"missing header", "", body, []string{secret}, now, ErrInvalidSignature},
		{"no v1", "t=" + strconv.FormatInt(now.Unix(), 10), body, []string{secret}, now, ErrInvalidSignature},
		{"no t", strings.SplitN(hdr, ",", 2)[1], body, []string{secret}, now, ErrInvalidSignature},
		{"bad hex", "t=" + strconv.FormatInt(now.Unix(), 10) + ",v1=zz", body, []string{secret}, now, ErrInvalidSignature},
		{"v0 only", strings.Replace(hdr, "v1=", "v0=", 1), body, []string{secret}, now, ErrInvalidSignature},
		{"two timestamps", hdr + ",t=1", body, []string{secret}, now, ErrInvalidSignature},
		{"timestamp swapped", "t=" + strconv.FormatInt(now.Unix()+1, 10) + "," + strings.SplitN(hdr, ",", 2)[1], body, []string{secret}, now, ErrInvalidSignature},
		// a genuine signature replayed after the tolerance window
		{"replayed late", hdr, body, []string{secret}, now.Add(301 * time.Second), ErrSignatureExpired},
		{"from the future", hdr, body, []string{secret}, now.Add(-10 * time.Minute), ErrSignatureExpired},
	}
	for _, c := range cases {
		if _, err := VerifyTimestamped(c.header, c.body, c.secrets, DefaultTolerance, c.now); !errors.Is(err, c.want) {
			t.Errorf("%s: err %v, want %v", c.name, err, c.want)
		}
	}

	// rotation: several v1 values and several secrets; any match verifies
	other := SignTimestamped("whsec_new", now, body)
	multi := hdr + "," + strings.SplitN(other, ",", 2)[1]
	for _, secrets := range [][]string{{secret}, {"whsec_new"}, {"whsec_unrelated", "whsec_new"}} {
		if _, err := VerifyTimestamped(multi, body, secrets, 0, now); err != nil {
			t.Errorf("rotation %v: %v", secrets, err)
		}
	}
	// spaces after commas and unknown schemes are tolerated
	if _, err := VerifyTimestamped(strings.ReplaceAll(hdr, ",", ", ")+", v0=abc", body, []string{secret}, 0, now); err != nil {
		t.Errorf("lenient parse: %v", err)
	}
	// errors are 401 problems
	if e := ErrInvalidSignature; e.Status() != 401 || ErrSignatureExpired.Status() != 401 {
		t.Fatal("status")
	}
}
