package config

import "testing"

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
