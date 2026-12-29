package config

import "testing"

func TestMissingSettingsAreNamedInAFixedOrder(t *testing.T) {
	for _, name := range []string{"DATABASE_URL", "QUEUE_URL", "RAZORPAY_WEBHOOK_SECRETS"} {
		t.Setenv(name, "")
	}
	want := "DATABASE_URL is not set\nQUEUE_URL is not set\nRAZORPAY_WEBHOOK_SECRETS is not set"
	for range 50 {
		if _, err := Load(); err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %s", err, want)
		}
	}
}
