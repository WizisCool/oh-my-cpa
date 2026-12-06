package exchangerate

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"
)

// TestPBTDecodeFrankfurterPartialFilterTotality verifies A7:
// injecting arbitrary non-display/non-ISO quotes (crypto/metals/4-char codes,
// even with bad rates/dates) alongside a complete set of DISPLAY_CURRENCIES
// NEVER aborts decoding and ALWAYS returns sorted valid display rates.
func TestPBTDecodeFrankfurterPartialFilterTotality(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA701, 0xF8A4))
	junkCodes := []string{"USDT", "AAVE", "USDC", "X", "12", "AB", "123", "cny", "USDX", "A-B", "XAU"}

	type wireRow struct {
		Date  string  `json:"date"`
		Base  string  `json:"base"`
		Quote string  `json:"quote"`
		Rate  float64 `json:"rate"`
	}

	for trial := 0; trial < 120; trial++ {
		date := fmt.Sprintf("2026-06-%02d", 1+rng.IntN(28))
		want := make(map[string]float64)
		var rows []wireRow
		for _, code := range DISPLAY_CURRENCIES {
			if code == "USD" {
				rows = append(rows, wireRow{Date: date, Base: "USD", Quote: "USD", Rate: 1})
				continue
			}
			val := 0.1 + float64(rng.IntN(2000))/10.0
			want[code] = val
			rows = append(rows, wireRow{Date: date, Base: "USD", Quote: code, Rate: val})
		}
		// Inject arbitrary non-display/non-ISO rows with bad values/dates.
		for _, bad := range junkCodes {
			if rng.IntN(2) == 0 {
				rows = append(rows, wireRow{Date: "not-a-date", Base: "BAD", Quote: bad, Rate: -5})
			}
		}
		rng.Shuffle(len(rows), func(i, j int) { rows[i], rows[j] = rows[j], rows[i] })

		payload, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeFrankfurter(payload)
		if err != nil {
			t.Fatalf("trial %d: DecodeFrankfurter failed despite complete DISPLAY_CURRENCIES: %v", trial, err)
		}
		if len(got) != len(want) {
			t.Fatalf("trial %d: got %d rates, want %d", trial, len(got), len(want))
		}
		for i, r := range got {
			if !IsDisplayCurrency(r.Currency) || r.Currency == "USD" || r.Rate <= 0 {
				t.Fatalf("trial %d: invalid currency/rate leaked: %+v", trial, r)
			}
			if i > 0 && got[i-1].Currency >= r.Currency {
				t.Fatalf("trial %d: output not strictly sorted: %s >= %s", trial, got[i-1].Currency, r.Currency)
			}
			if want[r.Currency] != r.Rate {
				t.Fatalf("trial %d: rate mismatch for %s: got %v want %v", trial, r.Currency, r.Rate, want[r.Currency])
			}
		}
	}
}
