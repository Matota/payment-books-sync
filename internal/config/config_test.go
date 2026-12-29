package config

import (
	"strings"
	"testing"
)

func TestAllMissingSettingsAreNamedInAFixedOrder(t *testing.T) {
	names := []string{
		"DATABASE_URL", "QUEUE_URL", "RAZORPAY_WEBHOOK_SECRETS", "RAZORPAY_KEY_ID", "RAZORPAY_KEY_SECRET",
		"ZOHO_CLIENT_ID", "ZOHO_CLIENT_SECRET", "ZOHO_REFRESH_TOKEN", "ZOHO_ORGANIZATION_ID", "ZOHO_ACCOUNT_ID",
		"GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET", "PUBLIC_URL", "SESSION_KEY",
	}
	want := ""
	for _, name := range names {
		t.Setenv(name, "")
		want += name + " is not set\n"
	}
	want = want[:len(want)-1]
	if _, err := Load(); err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

// With a short key, somebody could work it out and sign their own session.
func TestShortSessionKeyIsRefused(t *testing.T) {
	t.Setenv("SESSION_KEY", strings.Repeat("k", 31))
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SESSION_KEY is shorter than 32 characters") {
		t.Fatalf("error = %v, want one about SESSION_KEY", err)
	}
}
