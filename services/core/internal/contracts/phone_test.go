package contracts

import (
	"errors"
	"testing"
)

func TestNormalizePhoneValid(t *testing.T) {
	cases := map[string]string{
		"01712345678":      "+8801712345678",
		"8801712345678":    "+8801712345678",
		"+8801712345678":   "+8801712345678",
		"008801712345678":  "+8801712345678",
		"1712345678":       "+8801712345678",
		"+880 1712-345678": "+8801712345678",
		"017-1234-5678":    "+8801712345678",
		"(017) 1234 5678":  "+8801712345678",
		"০১৭১২৩৪৫৬৭৮":      "+8801712345678",
		"+৮৮০১৭১২৩৪৫৬৭৮": "+8801712345678",
		"01312345678":      "+8801312345678", // 013 Grameenphone
		"01412345678":      "+8801412345678", // 014 Banglalink
		"01512345678":      "+8801512345678", // 015 Teletalk
		"01612345678":      "+8801612345678", // 016 Airtel
		"01812345678":      "+8801812345678", // 018 Robi
		"01912345678":      "+8801912345678", // 019 Banglalink
		"  01712345678  ":  "+8801712345678",
		"+880 01712345678": "+8801712345678",
		"8800171234567 8":  "+8801712345678",
		"01712 345678":     "+8801712345678",
	}
	for in, want := range cases {
		got, err := NormalizePhone(in)
		if err != nil || got != want {
			t.Errorf("NormalizePhone(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestNormalizePhoneInvalid(t *testing.T) {
	for _, in := range []string{
		"", "0171234567", "017123456789", "01212345678", "01012345678", "01112345678",
		"02123456789", "+911712345678", "+1 415 555 0100", "0171234567a", "phone: 01712345678",
		"++8801712345678", "880171234567", "abc", "+", "0", "01712-34567-8-9",
	} {
		if got, err := NormalizePhone(in); err == nil {
			t.Errorf("NormalizePhone(%q) = %q, want error", in, got)
		} else if !errors.Is(err, ErrInvalidPhone) {
			t.Errorf("NormalizePhone(%q) err = %v, want ErrInvalidPhone", in, err)
		}
	}
}

func TestLocalPhoneAndHMAC(t *testing.T) {
	if LocalPhone("+8801712345678") != "01712345678" {
		t.Fatal("LocalPhone")
	}
	a := PhoneHMAC("pepper-1", "+8801712345678")
	if len(a) != 64 || a != PhoneHMAC("pepper-1", "+8801712345678") {
		t.Fatal("PhoneHMAC not deterministic hex sha256")
	}
	if a == PhoneHMAC("pepper-2", "+8801712345678") || a == PhoneHMAC("pepper-1", "+8801712345679") {
		t.Fatal("PhoneHMAC collision across pepper/number")
	}
}

func TestOrderTransitionsMatchContract(t *testing.T) {
	allowed := map[[2]OrderStatus]bool{}
	add := func(from OrderStatus, tos ...OrderStatus) {
		for _, to := range tos {
			allowed[[2]OrderStatus{from, to}] = true
		}
	}
	// contract §7: draft → pending_verification → (voice_confirming | advance_required) → ready_for_dispatch
	// → dispatched → delivered | refused | returned; cancelled from any pre-dispatch state.
	add(StatusDraft, StatusPendingVerification, StatusCancelled)
	add(StatusPendingVerification, StatusVoiceConfirming, StatusAdvanceRequired, StatusReadyForDispatch, StatusCancelled)
	add(StatusVoiceConfirming, StatusReadyForDispatch, StatusAdvanceRequired, StatusCancelled)
	add(StatusAdvanceRequired, StatusReadyForDispatch, StatusCancelled)
	add(StatusReadyForDispatch, StatusDispatched, StatusCancelled)
	add(StatusDispatched, StatusDelivered, StatusRefused, StatusReturned)
	for _, from := range OrderStatuses {
		for _, to := range OrderStatuses {
			if got := CanTransition(from, to); got != allowed[[2]OrderStatus{from, to}] {
				t.Errorf("CanTransition(%s, %s) = %v", from, to, got)
			}
		}
	}
	for _, s := range []OrderStatus{StatusDelivered, StatusRefused, StatusReturned, StatusCancelled} {
		if !s.Terminal() {
			t.Errorf("%s should be terminal", s)
		}
	}
	if err := CheckTransition(StatusDelivered, StatusDraft); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("CheckTransition err = %v", err)
	}
	if StatusDispatched.EventType() != "sales.order.dispatched" {
		t.Fatal("EventType")
	}
	for _, c := range Channels {
		if !c.Valid() {
			t.Errorf("channel %s invalid", c)
		}
	}
	if Channel("fax").Valid() {
		t.Fatal("unknown channel valid")
	}
}
