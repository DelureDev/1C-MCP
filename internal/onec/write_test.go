package onec

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"onec-mcp/internal/domain"
	"strings"
	"testing"
)

func TestWriteFailureClassificationAndNoRetry(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   *domain.Fault
	}{{500, `{}`, domain.WriteUnknown}, {504, `{}`, domain.WriteUnknown}, {200, `{}`, domain.WriteUnknown}, {400, `{}`, domain.Invalid}, {403, `{}`, domain.Denied}, {409, `{}`, domain.WriteConflict}, {404, `{}`, domain.Missing}} {
		hits := 0
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			if r.URL.Path != Root+"/write" || r.Method != "POST" || r.Header.Get("X-Expected-Instance") == "" {
				t.Error("route/binding", r.URL)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		c, e := New(s.URL, "u", "p", s.Client().Transport)
		if e != nil {
			t.Fatal(e)
		}
		i := sample(domain.CallID()).Data
		i.Operations = []string{"write"}
		body := map[string]any{"mode": "apply", "object": "Документ.А", "action": "post", "target_id": domain.CallID(), "request_id": domain.CallID(), "expected_version": strings.Repeat("a", 64)}
		_, f := c.Write(t.Context(), domain.CallID(), i, body)
		if f != tc.want || hits != 1 {
			t.Errorf("status %d fault %v hits %d", tc.status, f, hits)
		}
		i.Operations = nil
		_, f = c.Write(t.Context(), domain.CallID(), i, body)
		if f != domain.Denied || hits != 1 {
			t.Fatal("permission bypass", f, hits)
		}
		s.Close()
	}
}
func TestWriteSuccessCorrelation(t *testing.T) {
	id, request, target := domain.CallID(), domain.CallID(), domain.CallID()
	version := strings.Repeat("a", 64)
	for _, mutation := range []string{"", "request", "object", "target", "version", "extra"} {
		t.Run(mutation, func(t *testing.T) {
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				d := map[string]any{"state": "applied", "object": "Документ.А", "action": "post", "target_id": target, "version": version, "request_id": request}
				switch mutation {
				case "request":
					d["request_id"] = domain.CallID()
				case "object":
					d["object"] = "Документ.Б"
				case "target":
					d["target_id"] = domain.CallID()
				case "version":
					d["version"] = ""
				case "extra":
					d["extra"] = true
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"ok": true, "call_id": id, "data": d})
			}))
			defer s.Close()
			c, _ := New(s.URL, "u", "p", s.Client().Transport)
			i := sample(id).Data
			i.Operations = []string{"write"}
			d, f := c.Write(t.Context(), id, i, map[string]any{"mode": "apply", "object": "Документ.А", "action": "post", "target_id": target, "expected_version": version, "request_id": request})
			if mutation == "" {
				if f != nil || d["request_id"] != request {
					t.Fatal(d, f)
				}
			} else if f != domain.WriteUnknown {
				t.Fatal(mutation, d, f)
			}
		})
	}
}

func TestCreateBasedResponses(t *testing.T) {
	for _, mode := range []string{"preview", "apply", "status"} {
		for _, mutation := range []string{"", "target", "version", "object", "action"} {
			t.Run(mode+"/"+mutation, func(t *testing.T) {
				id, request, target := domain.CallID(), domain.CallID(), domain.CallID()
				version := strings.Repeat("a", 64)
				s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var input map[string]any
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
						t.Error(err)
					}
					if mode == "apply" && input["expected_version"] != version {
						t.Error("source version not forwarded")
					}
					d := map[string]any{"state": "applied", "object": "Документ.А", "action": "create_based", "target_id": target, "version": version, "request_id": request}
					if mode == "preview" {
						d["state"] = "preview"
						d["target_id"] = ""
					}
					switch mutation {
					case "target":
						if mode == "preview" {
							d["target_id"] = target
						} else {
							d["target_id"] = ""
						}
					case "version":
						d["version"] = ""
					case "object":
						d["object"] = "Справочник.А"
					case "action":
						d["action"] = "update"
					}
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(map[string]any{"ok": true, "call_id": id, "data": d})
				}))
				defer s.Close()
				c, _ := New(s.URL, "u", "p", s.Client().Transport)
				i := sample(id).Data
				i.Operations = []string{"write"}
				body := map[string]any{"mode": mode, "object": "Документ.А", "action": "create_based", "basis": map[string]any{"object": "Документ.Б", "id": domain.CallID()}}
				if mode == "apply" {
					body["request_id"] = request
					body["expected_version"] = version
				}
				if mode == "status" {
					body = map[string]any{"mode": mode, "request_id": request}
				}
				_, fault := c.Write(t.Context(), id, i, body)
				// Status has no input action to correlate; a valid other action is allowed.
				valid := mutation == "" || mode == "status" && mutation == "action"
				if valid && fault != nil {
					t.Fatal(fault)
				}
				if !valid {
					want := domain.BadReply
					if mode == "apply" {
						want = domain.WriteUnknown
					}
					if fault != want {
						t.Fatalf("got %v want %v", fault, want)
					}
				}
			})
		}
	}
}
