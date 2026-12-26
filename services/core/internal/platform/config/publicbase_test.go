package config

import "testing"

func TestPublicBase(t *testing.T) {
	c := Config{PublicBaseURL: " https://app.example.test/ "}
	for _, tc := range []struct{ setting, want string }{
		{"", "https://app.example.test"},
		{"   ", "https://app.example.test"},
		{" https://shop.example.test// ", "https://shop.example.test"},
	} {
		if got := c.PublicBase(tc.setting); got != tc.want {
			t.Errorf("PublicBase(%q) = %q, want %q", tc.setting, got, tc.want)
		}
	}
	if got := (Config{}).PublicBase(""); got != "" {
		t.Errorf("no origin at all: %q", got)
	}
}
