package domain

import "unicode/utf8"

const QueryBytes = 256 << 10

// Check the lower of the advertised instance limits and the protocol ceilings
// (the latter are applied separately by JSON Schema).
func WithinLimits(body map[string]any, limits Limits) bool {
	text, ok := body["query"].(string)
	params, pok := body["parameters"].([]any)
	n, nok := body["max_rows"].(float64)
	return ok && pok && nok && utf8.RuneCountInString(text) <= limits.QueryChars && len(params) <= limits.Parameters && n <= float64(limits.Rows)
}
