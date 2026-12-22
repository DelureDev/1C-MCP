package analysis

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"

	"onec-mcp/internal/domain"
)

// TextContent and StructuredContent carry separate JSON representations. The
// text copy may escape every character again. Reserve room for both envelopes.
const pageBytes = 78 << 10

type snapshot struct {
	key       [32]byte
	columns   json.RawMessage
	rows      []json.RawMessage
	cut       string
	truncated bool
	bytes     int
}

func pack(d map[string]any) *snapshot {
	rows := d["rows"].([]any)
	z := &snapshot{rows: make([]json.RawMessage, len(rows)), cut: d["cut_reason"].(string), truncated: d["truncated"].(bool)}
	rand.Read(z.key[:])
	raw, err := json.Marshal(d["columns"])
	if err != nil || len(raw) > pageBytes {
		return nil
	}
	z.columns = raw
	z.bytes = len(raw)
	for i, row := range rows {
		b, e := json.Marshal(row)
		if e != nil || len(b)+len(raw)+1 > pageBytes {
			return nil
		}
		z.rows[i] = b
		z.bytes += len(b) + 1
		if z.bytes > maxCached {
			return nil
		}
	}
	return z
}

// A key is generated for each result. A cursor need not carry a user, job,
// query, or field value. Reusing an old cursor is safe until close or expiry.
func (z *snapshot) cursor(at int) string {
	b := binary.BigEndian.AppendUint32(nil, uint32(at))
	h := hmac.New(sha256.New, z.key[:])
	h.Write(b)
	return base64.RawURLEncoding.EncodeToString(h.Sum(b))
}

func (z *snapshot) page(d map[string]any, cap int, a map[string]any) (map[string]any, *domain.Fault) {
	n, ok := a["limit"].(float64)
	token, tok := a["cursor"].(string)
	if !ok || n < 1 || math.Trunc(n) != n || n > float64(min(cap, 50)) || !tok {
		return nil, domain.Invalid
	}
	at := 0
	if token != "" {
		b, e := base64.RawURLEncoding.DecodeString(token)
		if e != nil || len(b) != 4+sha256.Size {
			return nil, badCursor
		}
		at = int(binary.BigEndian.Uint32(b))
		if at <= 0 || at >= len(z.rows) || !hmac.Equal([]byte(token), []byte(z.cursor(at))) {
			return nil, badCursor
		}
	}
	end, size := at, len(z.columns)
	for end < min(len(z.rows), at+int(n)) {
		size += len(z.rows[end]) + 1
		if size > pageBytes {
			break
		}
		end++
	}
	next := ""
	if end < len(z.rows) {
		if end == at {
			return nil, domain.TooLarge
		}
		next = z.cursor(end)
	}
	d["columns"], d["rows"] = z.columns, z.rows[at:end]
	d["offset"], d["row_count"], d["next_cursor"] = at, end-at, next
	return d, nil
}
