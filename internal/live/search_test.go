package live

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/onec"
	"onec-mcp/internal/profile"
)

func TestLiveMetadataContext(t *testing.T) {
	var count atomic.Int32
	var changed atomic.Bool
	user, instance := domain.CallID(), domain.CallID()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		login, secret, ok := r.BasicAuth()
		if !ok || login != "reader" || secret != "only-test" {
			t.Error("missing auth")
			w.WriteHeader(401)
			return
		}
		id := r.Header.Get("X-Call-Id")
		if len(id) != 36 {
			t.Error("no correlation id")
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch r.Method + " " + r.URL.Path {
		case "GET /ut" + onec.InfoPath:
			actualUser := user
			if changed.Load() {
				actualUser = domain.CallID()
			}
			info := domain.Info{
				Database: domain.Database{API: "1.0", CFE: "0.1.0-pilot", Config: "Образец", Version: "1.0", Revision: "r1", Platform: "8.3.27", Timezone: "Europe/Moscow", Extensions: []domain.Extension{{Name: "OneCMCP", Version: "0.1.0-pilot"}}},
				Instance: instance, User: actualUser, Scope: "accessible_to_current_user",
				References: []string{}, Operations: []string{"metadata.search", "query.execute"},
				Limits: domain.Limits{PageSize: 50, Bytes: 131072, Rows: 1, Columns: 1, QueryChars: 1, Parameters: 1},
			}
			json.NewEncoder(w).Encode(domain.Response{OK: true, CallID: id, Data: info})
		case "POST /ut" + onec.Root + "/metadata/search":
			if r.Header.Get("X-Expected-Instance") != instance || r.Header.Get("X-Expected-User") != user || r.Header.Get("X-Expected-Schema") != "r1" {
				t.Error("missing binding")
			}
			var fields map[string]any
			if json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 4 || fields["kind"] != "Документ" || fields["text"] != "Проба" || fields["limit"] != float64(1) || fields["cursor"] != "" {
				t.Error("invalid search request")
			}
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "call_id": id, "data": map[string]any{"items": []domain.MetadataItem{{Object: "Документ.Проба", Kind: "Документ", Synonym: "Проба"}}, "next_cursor": ""}})
		default:
			t.Error("unexpected route")
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	b := profile.LiveBase{Binding: domain.Binding{Base: domain.Base{ID: "ut", Label: "УТ"}, Instance: instance, User: user}, Endpoint: srv.URL + "/ut"}
	b.Credential = profile.CredentialTarget(b)
	p := profile.Profile{Format: profile.LiveFormat, LiveBases: []profile.LiveBase{b}}
	reader := &Reader{Profile: p, Store: fakeStore{b.Credential: Secret{"reader", "only-test"}}, Transport: srv.Client().Transport}
	service := app.New(p, reader)
	args := map[string]any{"base_id": "ut", "kind": "Документ", "text": "Проба", "limit": 1, "cursor": ""}
	result := service.Invoke(t.Context(), app.SearchMetadata, args)
	raw, _ := json.Marshal(result)
	if !result.OK || count.Load() != 2 || !strings.Contains(string(raw), "Документ.Проба") {
		t.Fatal(result.Error, count.Load())
	}
	for _, key := range []string{user, instance, "only-test", srv.URL, "credential"} {
		if strings.Contains(string(raw), key) {
			t.Fatal("internal connection info disclosed")
		}
	}
	changed.Store(true)
	if got := service.Invoke(t.Context(), app.SearchMetadata, args); got.Error != domain.Changed || count.Load() != 3 {
		t.Fatal("POST was not prevented after user change")
	}
}
