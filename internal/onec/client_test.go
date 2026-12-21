package onec

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"onec-mcp/internal/domain"
)

func sample(id string) domain.Response {
	return domain.Response{OK: true, CallID: id, Data: domain.Info{
		Database: domain.Database{API: "1.0", CFE: "0.1", Revision: "r1", Config: "Демо", Version: "v1", Platform: "8.3", Timezone: "UTC", Extensions: []domain.Extension{}, Complete: false},
		Instance: "00000000-0000-4000-8000-000000000001", User: "00000000-0000-4000-8000-000000000002",
		Scope: "accessible_to_current_user", Operations: []string{}, References: []string{},
		Limits: domain.Limits{Rows: 10, Columns: 64, Bytes: MaxResponse, QueryChars: 32768, Parameters: 64, PageSize: 50},
	}}
}

func TestSchemaAndCorrelation(t *testing.T) {
	id := domain.CallID()
	valid, _ := json.Marshal(sample(id))
	if _, err := decode(valid, id); err != nil {
		t.Fatal("valid rejected", err)
	}
	cases := []struct {
		from, to string
		want     *domain.Fault
	}{
		{id, domain.CallID(), domain.BadReply},
		{`"api_version":"1.0"`, `"api_version":"2.0"`, domain.Version},
		{`"extensions_complete":false,`, "", domain.BadReply},
		{`"configuration":`, `"untrusted":"secret","configuration":`, domain.BadReply},
		{`"max_rows":10`, `"max_rows":501`, domain.BadReply},
		{`"operations":[]`, `"operations":["unknown"]`, domain.BadReply},
		{`"scope":"accessible_to_current_user"`, `"scope":"all"`, domain.BadReply},
		{`"user_id":`, `"login":`, domain.BadReply},
		{`"ok":true`, `"ok":false`, domain.BadReply},
	}
	for _, c := range cases {
		modified := strings.Replace(string(valid), c.from, c.to, 1)
		if modified == string(valid) {
			t.Fatal("invalid fixture", c)
		}
		if data, err := decode([]byte(modified), id); err != c.want || data.User != "" {
			t.Errorf("%v: %v", c, err)
		}
	}
}

func TestHTTPSContract(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		name, password, ok := r.BasicAuth()
		if !ok || name != "person" || password != "secret" || r.URL.Path != "/pub"+InfoPath || r.Method != "GET" || r.Header.Get("Accept") != "application/json" || r.TLS == nil {
			t.Error("unexpected request")
			w.WriteHeader(400)
			return
		}
		id := r.Header.Get("X-Call-Id")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(sample(id))
	}))
	defer server.Close()
	c, err := New(server.URL+"/pub/", "person", "secret", server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	info, fault := c.Info(t.Context(), domain.CallID())
	if fault != nil || info.Config != "Демо" || n.Load() != 1 {
		t.Fatal(fault, info)
	}
}

func TestFailClosed(t *testing.T) {
	for _, addr := range []string{"http://127.0.0.1", "https://user:pass@demo.invalid", "https://example.invalid/?url=x", "https://example.invalid/#abc", "/pub"} {
		if _, err := New(addr, "", "", nil); err == nil {
			t.Fatal(addr)
		}
	}
	for _, tc := range []struct {
		name   string
		status int
		want   *domain.Fault
	}{
		{"401", 401, domain.Auth}, {"403", 403, domain.Denied}, {"404", 404, domain.Missing}, {"429", 429, domain.Busy},
		{"server error", 500, domain.BadReply}, {"redirect", 302, domain.BadReply}, {"HTML", 200, domain.BadReply},
		{"malformed", 200, domain.BadReply}, {"large", 200, domain.TooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if tc.name == "HTML" {
					w.Header().Set("Content-Type", "text/html")
				}
				if tc.status == 302 {
					w.Header().Set("Location", "/moved")
				}
				w.WriteHeader(tc.status)
				if tc.name == "large" {
					io.WriteString(w, strings.Repeat("X", MaxResponse+1))
					return
				}
				fmt.Fprintln(w, "secret")
			}))
			defer srv.Close()
			c, _ := New(srv.URL, "p", "secret", srv.Client().Transport)
			info, fault := c.Info(t.Context(), domain.CallID())
			if fault != tc.want || requests.Load() != 1 || info.User != "" || strings.Contains(fault.Error(), "secret") {
				t.Fatalf("fault=%v calls=%d", fault, requests.Load())
			}
		})
	}
}

func TestDeadlineAndTLS(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	c, _ := New(srv.URL, "p", "secret", &http.Transport{})
	if _, err := c.Info(t.Context(), domain.CallID()); err != domain.TLS {
		t.Fatal(err)
	}
	c, _ = New(srv.URL, "p", "secret", srv.Client().Transport)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.Info(ctx, domain.CallID()); err != domain.Timeout {
		t.Fatal(err)
	}
}
