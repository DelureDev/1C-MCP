package live

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/onec"
	"onec-mcp/internal/profile"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeStore map[string]Secret

func TestLocalIISDialAddress(t *testing.T) {
	for addr, want := range map[string]string{
		"localhost:8443":         "127.0.0.1:8443",
		"localhost:443":          "localhost:443",
		"db.example:8443":        "db.example:8443",
		"localhost.example:8443": "localhost.example:8443",
		"[::1]:8443":             "[::1]:8443",
	} {
		if got := dialAddress(addr); got != want {
			t.Errorf("dialAddress(%q) = %q, want %q", addr, got, want)
		}
	}
	tr := Transport()
	if tr.DialContext == nil || tr.Proxy != nil || tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.ServerName != "" {
		t.Fatal("expected direct dialing with certificate verification against the request host")
	}
}

func TestDiscoveryRequiresExactRouteAndGrant(t *testing.T) {
	r := &Reader{} // An invalid binding would return INVALID_REQUEST if reached.
	for _, route := range []domain.Route{domain.Search, domain.Describe, domain.Relations, domain.Report} {
		info := domain.Info{}
		if _, f := r.Read(t.Context(), "ut", domain.CallID(), info, route, nil); f != domain.Denied {
			t.Fatalf("ungranted %s reached authentication", route.Path)
		}
		info.Operations = []string{route.Operation, domain.Execute.Operation, domain.Validate.Operation}
		changed := route
		changed.Path = domain.Execute.Path
		for _, bad := range []domain.Route{changed, domain.Validate, domain.Execute} {
			if _, f := r.Read(t.Context(), "ut", domain.CallID(), info, bad, nil); f != domain.Denied {
				t.Fatalf("unexpected route allowed %v", bad)
			}
		}
		if _, f := r.Read(t.Context(), "ut", domain.CallID(), info, route, nil); f != domain.Invalid {
			t.Fatalf("granted route %s skipped binding validation", route.Path)
		}
	}
}

func (s fakeStore) Read(k string) (Secret, error) {
	v, ok := s[k]
	if !ok {
		return Secret{}, errors.New("missing")
	}
	return v, nil
}
func (s fakeStore) Write(k string, v Secret) error { s[k] = v; return nil }
func TestLiveTLSBindingsAndTools(t *testing.T) {
	instance := "00000000-0000-4000-8000-000000000001"
	user := "00000000-0000-4000-8000-000000000002"
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		login, password, ok := r.BasicAuth()
		if !ok || login != "test" || password != "fake" || r.URL.Path != "/pub"+onec.InfoPath {
			t.Error("unexpected request")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(domain.Response{OK: true, CallID: r.Header.Get("X-Call-Id"), Data: domain.Info{Database: domain.Database{API: "1.0", CFE: "0.1", Revision: "r1", Config: "Тест", Version: "v1", Platform: "8.3", Timezone: "UTC", Extensions: []domain.Extension{}, Complete: false}, Instance: instance, User: user, Scope: "accessible_to_current_user", Operations: []string{"metadata.search", "query.execute"}, References: []string{}, Limits: domain.Limits{Rows: 10, Columns: 64, Bytes: onec.MaxResponse, QueryChars: 32768, Parameters: 64, PageSize: 50}}})
	}))
	defer server.Close()
	b := profile.LiveBase{Binding: domain.Binding{Base: domain.Base{ID: "ut", Label: "УТ"}, Instance: instance, User: user}, Endpoint: server.URL + "/pub"}
	b.Credential = profile.CredentialTarget(b)
	p := profile.Profile{Format: profile.LiveFormat, LiveBases: []profile.LiveBase{b}}
	store := fakeStore{b.Credential: {Login: "test", Password: "fake"}}
	r := &Reader{Profile: p, Store: store, Transport: server.Client().Transport}
	i, f := r.Info(t.Context(), "ut", domain.CallID())
	if f != nil || len(i.Operations) != 1 || i.Operations[0] != "metadata.search" {
		t.Fatal(i, f)
	}
	s := app.New(p, r)
	if len(s.Tools()) != 12 {
		t.Fatal(s.Tools())
	}
	caps := s.Call(t.Context(), app.Capabilities, "ut")
	if !caps.OK || len(caps.Data.(map[string]any)["tools"].([]string)) != 7 {
		t.Fatal("expected only the connection and search tools on an old publication", caps)
	}
	if got := s.Invoke(t.Context(), app.DescribeObject, map[string]any{"base_id": "ut", "object": "Документ.Тест", "limit": 1, "cursor": ""}); got.Error != domain.Denied {
		t.Fatal("describe must require its own advertised operation", got)
	}
	result := s.Call(t.Context(), app.Info, "ut")
	raw, _ := json.Marshal(result)
	var packet map[string]any
	json.Unmarshal(raw, &packet)
	if packet["data"].(map[string]any)["demo"] != false {
		t.Fatal(string(raw))
	}
	before := calls
	if s.Invoke(t.Context(), app.Execute, map[string]any{"base_id": "ut", "query": "x"}).OK || calls != before {
		t.Fatal("forbidden route contacted")
	}
	if _, f = r.Read(t.Context(), "ut", domain.CallID(), i, domain.Execute, map[string]any{}); f != domain.Denied {
		t.Fatal(f)
	}
	r.Profile.LiveBases = append([]profile.LiveBase(nil), p.LiveBases...)
	r.Profile.LiveBases[0].Endpoint += "/changed"
	if _, f = r.Info(t.Context(), "ut", domain.CallID()); f != domain.Invalid {
		t.Fatal("swapped endpoint", f)
	}
	r.Profile = p
	r.Profile.LiveBases = append([]profile.LiveBase(nil), p.LiveBases...)
	r.Profile.LiveBases[0].Instance = user
	r.Profile.LiveBases[0].Credential = profile.CredentialTarget(r.Profile.LiveBases[0])
	store[r.Profile.LiveBases[0].Credential] = Secret{"test", "fake"}
	if _, f = r.Info(t.Context(), "ut", domain.CallID()); f != domain.Changed {
		t.Fatal("wrong instance", f)
	}
	r.Profile = profile.Profile{Format: profile.LiveFormat, LiveBases: []profile.LiveBase{b}}
	r.Transport = Transport()
	if _, f = r.Info(t.Context(), "ut", domain.CallID()); f == nil {
		t.Fatal("untrusted TLS accepted")
	}
}
func TestLiveURL(t *testing.T) {
	for _, raw := range []string{"http://host/pub", "https://u:p@host/pub", "https://host/pub?q=secret", "https://host/pub#f", "https://host/../pub", "https://host/%2fpub", "https://host/pub?"} {
		if _, e := profile.CanonicalEndpoint(raw); e == nil {
			t.Fatal(raw)
		}
	}
	tr := Transport()
	if tr.Proxy != nil || tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("unsafe transport")
	}
}
func TestProvisionTwoBasesAndFailure(t *testing.T) {
	instance := "00000000-0000-4000-8000-000000000001"
	second := "00000000-0000-4000-8000-000000000003"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		current := instance
		if strings.HasPrefix(r.URL.Path, "/bp/") {
			current = second
		}
		login, _, _ := r.BasicAuth()
		userID := "00000000-0000-4000-8000-000000000002"
		if login == "wrong-user" {
			userID = second
		}
		json.NewEncoder(w).Encode(domain.Response{OK: true, CallID: r.Header.Get("X-Call-Id"), Data: domain.Info{Database: domain.Database{API: "1.0", CFE: "0.1", Revision: "r1", Config: "Тест", Version: "v1", Platform: "8.3", Timezone: "UTC", Extensions: []domain.Extension{}, Complete: false}, Instance: current, User: userID, Scope: "accessible_to_current_user", Operations: []string{"metadata.search"}, References: []string{}, Limits: domain.Limits{Rows: 10, Columns: 64, Bytes: onec.MaxResponse, QueryChars: 32768, Parameters: 64, PageSize: 50}}})
	}))
	defer server.Close()
	dir := t.TempDir()
	vault := fakeStore{}
	prompts := 0
	prompt := func() (Secret, error) { prompts++; return Secret{"private-login", "private-password"}, nil }
	for _, base := range []string{"ut", "bp", "ut"} {
		expected := instance
		if base == "bp" {
			expected = second
		}
		if e := connect(t.Context(), dir, base, base, server.URL+"/"+base, expected, prompt, vault, server.Client().Transport); e != nil {
			t.Fatal(e)
		}
	}
	if len(vault) != 2 || prompts != 3 {
		t.Fatal("not idempotent", len(vault), prompts)
	}
	path := filepath.Join(dir, "profile.json")
	p, e := profile.Load(path)
	if e != nil || len(p.LiveBases) != 2 {
		t.Fatal(p, e)
	}
	key := p.LiveBases[0].Credential
	delete(vault, key)
	if e := connect(t.Context(), dir, "ut", "ut", server.URL+"/ut", instance, prompt, vault, server.Client().Transport); e != nil || vault[key].Password != "private-password" {
		t.Fatal("repair", e)
	}
	wrong := func() (Secret, error) { return Secret{"wrong-user", "secret"}, nil }
	if e := connect(t.Context(), dir, "ut", "ut", server.URL+"/ut", instance, wrong, vault, server.Client().Transport); e != domain.Changed || vault[key].Login != "private-login" {
		t.Fatal("replacement", e)
	}
	if e := connect(t.Context(), dir, "copy", "copy", server.URL+"/copy", instance, prompt, vault, server.Client().Transport); e == nil {
		t.Fatal("accepted duplicate instance")
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "private-") {
		t.Fatal("credentials leaked")
	}
	if e := connect(t.Context(), dir, "ut", "ut", server.URL+"/swapped", instance, prompt, vault, server.Client().Transport); e == nil {
		t.Fatal("overwrote binding")
	}
	if e := connect(t.Context(), dir, "wrong", "wrong", server.URL, "00000000-0000-4000-8000-000000000099", prompt, vault, server.Client().Transport); e != domain.Changed {
		t.Fatal(e)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(raw) || len(vault) != 2 {
		t.Fatal("failure changed saved state")
	}
}
func TestNoRedirect(t *testing.T) {
	reached := false
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer target.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer server.Close()
	c, e := onec.New(server.URL, "fake", "fake", server.Client().Transport)
	if e != nil {
		t.Fatal(e)
	}
	if _, f := c.Info(t.Context(), domain.CallID()); f == nil || reached {
		t.Fatal("redirect followed", f)
	}
}

func TestLiveQueryOptInAndUnknownExecution(t *testing.T) {
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/pub"+onec.Root+domain.Execute.Path {
			t.Error("wrong route")
		}
		w.WriteHeader(http.StatusGatewayTimeout)
	}))
	defer server.Close()
	binding := domain.Binding{Base: domain.Base{ID: "ut", Label: "УТ"}, Instance: "00000000-0000-4000-8000-000000000001", User: "00000000-0000-4000-8000-000000000002"}
	b := profile.LiveBase{Binding: binding, Endpoint: server.URL + "/pub"}
	b.Credential = profile.CredentialTarget(b)
	p := profile.Profile{Format: profile.LiveFormat, LiveBases: []profile.LiveBase{b}}
	r := &Reader{Profile: p, Store: fakeStore{b.Credential: {Login: "test", Password: "fake"}}, Transport: server.Client().Transport}
	i := domain.Info{Instance: b.Instance, User: b.User, Operations: []string{domain.Execute.Operation, domain.Validate.Operation}, Limits: domain.Limits{Rows: 10, QueryChars: 8192, Parameters: 16}}
	body := map[string]any{"query": "ВЫБРАТЬ РАЗРЕШЕННЫЕ Т.Код ИЗ Справочник.Тест КАК Т", "parameters": []any{}, "max_rows": 1}
	check := func(route domain.Route, want *domain.Fault) {
		t.Helper()
		if _, f := r.Read(t.Context(), "ut", domain.CallID(), i, route, body); f != want {
			t.Fatalf("expected %v, got %v", want, f)
		}
	}
	check(domain.Execute, domain.Denied)
	check(domain.Validate, domain.Denied)
	i.CFE = "0.8.0-pilot"
	check(domain.Totals, domain.Denied)
	r.AllowQueries = true
	if len(app.New(p, r).Tools()) != 20 {
		t.Fatal("query tools missing")
	}
	i.Operations = i.Operations[:1]
	check(domain.Execute, domain.Denied)
	check(domain.Totals, domain.Denied)
	i.Operations = i.Operations[:2]
	i.CFE = "0.7.0-pilot"
	check(domain.Totals, domain.Denied)
	i.CFE = "0.8.0-pilot"
	forged := domain.Execute
	forged.Path = domain.Validate.Path
	check(forged, domain.Denied)
	r.active.Store(i.Instance, struct{}{})
	check(domain.Validate, domain.Busy)
	r.active.Delete(i.Instance)
	check(domain.Execute, domain.ExecutionUnknown)
	check(domain.Execute, domain.Busy)
	check(domain.Validate, domain.Busy)
	check(domain.Totals, domain.Busy)
	if calls != 1 {
		t.Fatalf("unexpected HTTP calls %d", calls)
	}
	// A new process might dispatch totals first. The quarantine must work
	// in both directions, including after a validation call is attempted.
	r = &Reader{Profile: p, Store: r.Store, Transport: r.Transport, AllowQueries: true}
	i.Limits.Columns = 16
	body = map[string]any{"register": "РегистрНакопления.Склад", "mode": "balance",
		"dimensions": []string{"Товар"}, "resources": []string{"Количество"},
		"end": "2019-01-28T10:00:00", "filters": []any{}, "max_rows": 1}
	check(domain.Totals, domain.ExecutionUnknown)
	check(domain.Validate, domain.Busy)
	check(domain.Execute, domain.Busy)
	check(domain.Totals, domain.Busy)
	if calls != 2 {
		t.Fatalf("unexpected HTTP calls %d", calls)
	}
}
