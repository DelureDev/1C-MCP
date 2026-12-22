package domain

import (
	"math"
	"unicode/utf8"
)

const QueryBytes = 256 << 10

// Check the lower of the advertised instance limits and the protocol ceilings
// (the latter are applied separately by JSON Schema).
func WithinLimits(body map[string]any, limits Limits) bool {
	text, ok := body["query"].(string)
	params, pok := body["parameters"].([]any)
	n, nok := body["max_rows"].(float64)
	chars := utf8.RuneCountInString(text)
	return ok && pok && nok && chars >= 1 && chars <= min(limits.QueryChars, 65536) &&
		len(params) <= min(limits.Parameters, 128) && n >= 1 && n <= float64(min(limits.Rows, 1000)) &&
		n == math.Trunc(n)
}
