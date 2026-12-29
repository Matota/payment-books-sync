package razorpay

import "testing"

func TestSignedByAny(t *testing.T) {
	body := []byte(`{"event":"payment.captured"}`)
	// From: printf '%s' '{"event":"payment.captured"}' | openssl dgst -sha256 -hmac old
	const signedWithOld = "7517a0a3fbe5cc3680a626d5178088c892ddb53632953ddaee4f294c026d403a"

	tests := []struct {
		name      string
		body      []byte
		signature string
		secrets   []string
		want      bool
	}{
		{"current secret", body, signedWithOld, []string{"old"}, true},
		{"previous secret during a change", body, signedWithOld, []string{"new", "old"}, true},
		{"wrong secret", body, signedWithOld, []string{"new"}, false},
		{"changed body", []byte(`{"event":"payment.captured" }`), signedWithOld, []string{"old"}, false},
		{"no signature", body, "", []string{"old"}, false},
		{"no secrets", body, signedWithOld, nil, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := SignedByAny(test.body, test.signature, test.secrets); got != test.want {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestParseEventRejectsIncompleteBodies(t *testing.T) {
	for _, body := range []string{``, `[]`, `{}`, `{"event":"payment.captured"}`, `{"created_at":1767000000}`} {
		if _, err := ParseEvent([]byte(body)); err == nil {
			t.Errorf("ParseEvent(%q) succeeded, want an error", body)
		}
	}
}
