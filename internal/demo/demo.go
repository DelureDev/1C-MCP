// Package demo provides two private, loopback-only HTTPS simulations.
// No address, login or identity is taken from the MCP arguments.
package demo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/onec"
	"onec-mcp/internal/page"
)

type fixture struct {
	config, version, revision, zone, instance string
	users                                     map[string]string
	rows                                      int
}

var fixtures = map[string]fixture{
	"demo_ut": {
		config: "УправлениеТорговлей", version: "11.5.0-demo", revision: "ut-v3", zone: "Europe/Moscow", rows: 500,
		instance: "11000000-0000-4000-8000-000000000001",
		users:    map[string]string{"analyst": "31000000-0000-4000-8000-000000000001"},
	},
	"demo_bp": {
		config: "БухгалтерияПредприятия", version: "3.0.0-demo", revision: "bp-v3", zone: "Asia/Yekaterinburg", rows: 200,
		instance: "22000000-0000-4000-8000-000000000002",
		users:    map[string]string{"analyst": "32000000-0000-4000-8000-000000000001", "accountant": "32000000-0000-4000-8000-000000000002"},
	},
}

func (f fixture) handler(token string, observe func(string, string)) http.Handler {
	var cursors page.Store
	slot := make(chan struct{}, 1)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		getInfo := r.URL.Path == onec.InfoPath && r.Method == http.MethodGet
		var route domain.Route
		if r.Method == http.MethodPost {
			for _, candidate := range domain.Routes() {
				if r.URL.Path == onec.Root+candidate.Path {
					route = candidate
				}
			}
		}
		if (!getInfo && route.Path == "") || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		id := r.Header.Get("X-Call-Id")
		if id == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if getInfo {
			observe(id, "GET /info")
		} else {
			observe(id, "POST "+route.Path)
		}
		login, secret, ok := r.BasicAuth()
		if !ok || secret != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		user, ok := f.users[login]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		info := domain.Info{
			Database: domain.Database{
				API: "1.0", CFE: "0.3.0-demo", Config: f.config, Version: f.version, Revision: f.revision,
				Platform: "8.3.27-demo", Timezone: f.zone, Complete: true,
				Extensions: []domain.Extension{{Name: "OneCMCPDemo", Version: "0.3.0-demo"}},
			},
			Instance: f.instance, User: user, Operations: permitted(login), References: []string{"Справочник", "Документ"},
			Limits: domain.Limits{Rows: f.rows, Columns: 64, Bytes: onec.MaxResponse, QueryChars: 32768, Parameters: 64, PageSize: 50},
			Scope:  "accessible_to_current_user",
		}
		if info.Instance == fixtures["demo_bp"].instance {
			info.References = append(info.References, "ПланСчетов")
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if !getInfo {
			serveRead(w, r, info, login, id, route, &cursors, slot)
			return
		}
		json.NewEncoder(w).Encode(domain.Response{OK: true, CallID: id, Data: info})
	})
}

// Servers start only on a bound /info call. Discovery and list_bases are offline.
type Reader struct {
	persona string
	observe func(string, string, string)
	mu      sync.Mutex
	servers map[string]*httptest.Server
	clients map[string]*onec.Client
}

func New(persona string, observe func(string, string, string)) *Reader {
	return &Reader{persona: persona, observe: observe, servers: make(map[string]*httptest.Server), clients: make(map[string]*onec.Client)}
}

func (d *Reader) client(base string) (*onec.Client, *domain.Fault) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.clients[base]; c != nil {
		return c, nil
	}
	f, ok := fixtures[base]
	if !ok {
		return nil, domain.Unavailable
	}
	token := domain.CallID()
	h := f.handler(token, func(id, op string) {
		if d.observe != nil {
			d.observe(base, id, op)
		}
	})
	s := httptest.NewTLSServer(h)
	c, err := onec.New(s.URL, d.persona, token, s.Client().Transport)
	if err != nil {
		s.Close()
		return nil, domain.Transport
	}
	d.servers[base] = s
	d.clients[base] = c
	return c, nil
}

func (d *Reader) Info(ctx context.Context, base, id string) (domain.Info, *domain.Fault) {
	client, err := d.client(base)
	if err != nil {
		return domain.Info{}, err
	}
	return client.Info(ctx, id)
}

func (d *Reader) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.servers {
		s.Close()
	}
	clear(d.clients)
	clear(d.servers)
}
