// Package wire rejects ambiguous JSON before decoding credentials, bindings or tool arguments.
package wire

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

// V1 consistently uses lowercase field names. encoding/json normally accepts
// alternate case for struct keys and silently merges repeated fields.
func Valid(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !value(d, 0) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

func value(d *json.Decoder, depth int) bool {
	if depth > 16 {
		return false
	}
	tok, err := d.Token()
	if err != nil {
		return false
	}
	switch tok {
	case json.Delim('{'):
		keys := map[string]bool{}
		for d.More() {
			field, err := d.Token()
			key, ok := field.(string)
			if err != nil || !ok || keys[key] || strings.ToLower(key) != key {
				return false
			}
			keys[key] = true
			if !value(d, depth+1) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}')
	case json.Delim('['):
		for d.More() {
			if !value(d, depth+1) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim(']')
	default:
		return true
	}
}
