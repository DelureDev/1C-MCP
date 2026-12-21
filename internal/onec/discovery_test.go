package onec

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"onec-mcp/internal/domain"
)

func TestDiscoveryRejectsMismatchedReply(t *testing.T) {
	for _, test := range []string{"valid", "other-object", "other-relation", "other-call", "extra-field", "over-limit", "missing-array", "bad-cursor"} {
		t.Run(test, func(t *testing.T) {
			info := sample(domain.CallID()).Data
			info.Operations = []string{"metadata.relations"}
			const name = "Справочник.Склады"
			id := domain.CallID()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/pub"+Root+"/metadata/relations" ||
					r.Header.Get("X-Call-Id") != id || r.Header.Get("X-Expected-Instance") != info.Instance ||
					r.Header.Get("X-Expected-User") != info.User || r.Header.Get("X-Expected-Schema") != info.Revision {
					t.Error("incorrect context or route")
				}
				item := map[string]any{"object": "Справочник.Тест", "path": "Склад"}
				data := map[string]any{"object": name, "relation": "incoming", "items": []any{item}, "next_cursor": ""}
				packet := map[string]any{"call_id": id, "data": data, "ok": true}
				switch test {
				case "other-object":
					data["object"] = "Справочник.Тест"
				case "other-relation":
					data["relation"] = "outgoing"
				case "other-call":
					packet["call_id"] = domain.CallID()
				case "extra-field":
					data["unsafe"] = "discard"
				case "over-limit":
					data["items"] = []any{item, item}
				case "missing-array":
					delete(data, "items")
				case "bad-cursor":
					data["next_cursor"] = "same"
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(packet)
			}))
			defer server.Close()
			c, err := New(server.URL+"/pub", "analyst", "temporary", server.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			body := map[string]any{"object": name, "limit": 1, "relation": "incoming", "cursor": "same"}
			result, fault := c.Read(t.Context(), id, info, domain.Relations, body)
			if test == "valid" {
				if fault != nil || result["object"] != name {
					t.Fatal(result, fault)
				}
			} else if fault != domain.BadReply || result != nil {
				t.Fatal(test, result, fault)
			}
		})
	}
}
