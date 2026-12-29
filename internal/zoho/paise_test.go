package zoho

import (
	"encoding/json"
	"testing"
)

func TestPaiseAreExact(t *testing.T) {
	for text, want := range map[string]Paise{
		`1234.56`: 123456, `0.1`: 10, `500`: 50000, `40.60`: 4060, `"12.3"`: 1230, `10.000000`: 1000, `-0.05`: -5, `""`: 0,
	} {
		var got Paise
		if err := json.Unmarshal([]byte(text), &got); err != nil || got != want {
			t.Errorf("%s = %d, error %v; want %d", text, got, err, want)
		}
	}
	for _, text := range []string{`1.005`, `"abc"`, `1e3`} {
		var got Paise
		if err := json.Unmarshal([]byte(text), &got); err == nil {
			t.Errorf("%s was read as %d, want an error", text, got)
		}
	}
	for amount, want := range map[Paise]string{4060: `40.60`, 5: `0.05`, -5: `-0.05`, 50000: `500.00`} {
		if got, err := json.Marshal(amount); err != nil || string(got) != want {
			t.Errorf("%d = %s, error %v; want %s", amount, got, err, want)
		}
	}
}
