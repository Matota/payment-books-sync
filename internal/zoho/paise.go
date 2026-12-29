package zoho

import (
	"fmt"
	"strconv"
	"strings"
)

// Paise is an amount of money. Zoho sends rupees with decimals, which floating
// point numbers cannot hold exactly.
type Paise int64

func (p Paise) String() string {
	sign := ""
	if p < 0 {
		sign, p = "-", -p
	}
	return fmt.Sprintf("%s%d.%02d", sign, p/100, p%100)
}

// MarshalJSON writes rupees as a JSON number.
func (p Paise) MarshalJSON() ([]byte, error) { return []byte(p.String()), nil }

// UnmarshalJSON reads rupees from a JSON number or string.
func (p *Paise) UnmarshalJSON(data []byte) error {
	text := strings.Trim(string(data), `"`)
	if text == "" || text == "null" {
		*p = 0
		return nil
	}
	whole, fraction, _ := strings.Cut(text, ".")
	digits := strings.TrimRight(fraction, "0")
	if len(digits) > 2 {
		return fmt.Errorf("amount %s has parts of a paisa", text)
	}
	value, err := strconv.ParseInt(whole+(digits + "00")[:2], 10, 64)
	if err != nil {
		return fmt.Errorf("amount %q is not a number", text)
	}
	*p = Paise(value)
	return nil
}
