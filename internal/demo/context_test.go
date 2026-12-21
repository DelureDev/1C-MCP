package demo

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/onec"
)

func TestDirectPOSTValidatesActualContext(t *testing.T) {
	f := fixtures["demo_bp"]
	h := f.handler("test", func(string, string) {})
	for _, test := range []struct {
		label string
		want  int
	}{
		{"ok", 200}, {"id", 409}, {"user", 409}, {"revision", 409}, {"missing", 409}, {"auth", 401}, {"spoof", 400}, {"denied", 403},
	} {
		t.Run(test.label, func(t *testing.T) {
			path := domain.Search.Path
			raw := `{"text":"","kind":"","limit":1,"cursor":""}`
			if test.label == "denied" {
				path = domain.Report.Path
				raw = `{"object":"Отчет.НатуральнаяРеализация","limit":1,"cursor":""}`
			}
			if test.label == "spoof" {
				raw = `{"text":"","kind":"","limit":1,"cursor":"","requestedUser":"other"}`
			}
			req := httptest.NewRequest(http.MethodPost, onec.Root+path, bytes.NewBufferString(raw))
			req.SetBasicAuth("accountant", "test")
			req.Header.Set("X-Call-Id", domain.CallID())
			req.Header.Set("X-Expected-Instance", f.instance)
			req.Header.Set("X-Expected-User", f.users["accountant"])
			req.Header.Set("X-Expected-Schema", f.revision)
			switch test.label {
			case "id":
				req.Header.Set("X-Expected-Instance", domain.CallID())
			case "user":
				req.Header.Set("X-Expected-User", f.users["analyst"])
			case "revision":
				req.Header.Set("X-Expected-Schema", "v0")
			case "missing":
				req.Header.Del("X-Expected-User")
			case "auth":
				req.SetBasicAuth("accountant", "wrong")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != test.want {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}
