package live

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
	"slices"
	"testing"
)

func TestWriteRequiresOptInAndCurrentGrant(t *testing.T) {
	for _, allow := range []bool{false, true} {
		r := &Reader{AllowWrites: allow}
		for _, grant := range []bool{false, true} {
			i := domain.Info{}
			if grant {
				i.Operations = []string{"write"}
			}
			_, f := r.Write(t.Context(), "base", domain.CallID(), i, nil)
			want := domain.Denied
			if allow && grant {
				want = domain.Invalid
			}
			if f != want {
				t.Fatalf("allow %v grant %v: %v", allow, grant, f)
			}
		}
	}
}

func TestFullGrantsAndWriteFlag(t *testing.T) {
	instance, user := domain.CallID(), domain.CallID()
	ops := []string{"metadata.search", "metadata.describe", "metadata.relations", "reports.schema", "query.validate", "query.execute", "write"}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/hs/onec_mcp/v1/info" {
			t.Error("unexpected dispatch")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(domain.Response{OK: true, CallID: r.Header.Get("X-Call-Id"), Data: domain.Info{
			Database: domain.Database{API: "1.0", CFE: "0.8.0-pilot", Revision: "r2", Config: "Демо", Version: "v1", Platform: "8.3", Timezone: "UTC", Extensions: []domain.Extension{}},
			Instance: instance, User: user, Operations: ops, Scope: "accessible_to_current_user", References: []string{},
			Limits: domain.Limits{Rows: 10, Columns: 16, Bytes: 131072, QueryChars: 8192, Parameters: 16, PageSize: 50},
		}})
	}))
	defer server.Close()
	b := profile.LiveBase{Binding: domain.Binding{Base: domain.Base{ID: "ut", Label: "УТ"}, Instance: instance, User: user}, Endpoint: server.URL}
	b.Credential = profile.CredentialTarget(b)
	p := profile.Profile{Format: profile.LiveFormat, LiveBases: []profile.LiveBase{b}}
	for _, q := range []bool{false, true} {
		for _, w := range []bool{false, true} {
			r := &Reader{Profile: p, Store: fakeStore{b.Credential: {Login: "test", Password: "fake"}}, Transport: server.Client().Transport, AllowQueries: q, AllowWrites: w}
			s := app.New(p, r)
			permissions := s.Call(t.Context(), app.Permissions, "ut")
			if !permissions.OK {
				t.Fatal(permissions.Error)
			}
			data := permissions.Data.(map[string]any)
			if data["read_only"] != !w || data["can_execute_query"] != q {
				t.Fatal(data)
			}
			capabilities := s.Call(t.Context(), app.Capabilities, "ut")
			if !capabilities.OK {
				t.Fatal(capabilities.Error)
			}
			tools := capabilities.Data.(map[string]any)["tools"].([]string)
			if !slices.Equal(tools, s.Tools()) || slices.Contains(tools, app.ApplyChange) != w || slices.Contains(tools, app.Execute) != q {
				t.Fatal(tools)
			}
			ops = ops[:6]
			if w && s.Call(t.Context(), app.WritePolicy, "ut").Error != domain.Denied {
				t.Fatal("revocation ignored")
			}
			ops = ops[:7]
		}
	}
}
