package currency

import "strings"

// DefaultRates maps ISO 4217 currency codes to approximate IDR value.
// Update periodically or replace with a live-rate API.
var DefaultRates = map[string]float64{
	"IDR": 1,
	"USD": 16500,
	"EUR": 18200,
	"SGD": 12500,
	"MYR": 3800,
	"JPY": 110,
	"GBP": 21500,
	"AUD": 10800,
	"CNY": 2300,
	"KRW": 12,
	"THB": 470,
	"SAR": 4400,
	"AED": 4500,
}

// ToIDR converts amount in the given currency to IDR.
// customRate overrides the default table when > 0.
// Returns amount unchanged for unknown currencies.
func ToIDR(amount float64, cur string, customRate float64) float64 {
	cur = strings.ToUpper(strings.TrimSpace(cur))
	if cur == "" || cur == "IDR" {
		return amount
	}
	if customRate > 0 {
		return amount * customRate
	}
	if rate, ok := DefaultRates[cur]; ok {
		return amount * rate
	}
	return amount
}
