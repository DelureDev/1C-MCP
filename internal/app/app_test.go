package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
)

type stub struct {
	current domain.Info
	calls   int
	fault   *domain.Fault
}

func (s *stub) Info(context.Context, string, string) (domain.Info, *domain.Fault) {
	s.calls++
	return s.current, s.fault
}

func TestRouting(t *testing.T) {
	for _, persona := range []string{"analyst", "accountant"} {
		p, err := profile.New(persona)
		if err != nil {
			t.Fatal(err)
		}
		r := new(stub)
		service := New(p, r)
		result := service.Call(t.Context(), List, "")
		text, _ := json.Marshal(result)
		if !result.OK || strings.Contains(string(text), "expected_") || strings.Contains(string(text), "demo_ut") != (persona == "analyst") {
			t.Fatal(string(text))
		}
		for _, pair := range [][2]string{{Info, ""}, {Info, "other"}, {List, "demo_bp"}, {"execute_query", "demo_bp"}} {
			if result := service.Call(t.Context(), pair[0], pair[1]); result.OK || result.Data != nil {
				t.Fatal(pair, result)
			}
		}
		if persona == "accountant" && service.Call(t.Context(), Info, "demo_ut").Error != domain.Unavailable {
			t.Fatal("hidden base visible")
		}
		if r.calls != 0 {
			t.Fatal("unexpected requests", r.calls)
		}
	}
}

func TestEveryReadRevalidatesIdentityAndVersion(t *testing.T) {
	p, _ := profile.New(profile.Analyst)
	b := p.Bases[0]
	original := domain.Info{Database: domain.Database{API: "1.0", Config: "Demo", Revision: "same"}, User: b.User, Instance: b.Instance, Operations: []string{}}
	for _, tool := range []string{Info, Capabilities, Permissions} {
		t.Run(tool, func(t *testing.T) {
			r := &stub{current: original}
			service := New(p, r)
			ok := service.Call(t.Context(), tool, b.ID)
			data, _ := json.Marshal(ok)
			if !ok.OK || strings.Contains(string(data), b.User) || strings.Contains(string(data), b.Instance) {
				t.Fatal(string(data))
			}
			for _, change := range []string{"user", "instance", "version", "forbidden"} {
				r.current = original
				want := domain.Changed
				switch change {
				case "user":
					r.current.User = "other"
				case "instance":
					r.current.Instance = "other"
				case "version":
					r.current.API = "2.0"
					want = domain.Version
				case "forbidden":
					r.fault = domain.Denied
					want = domain.Denied
				}
				res := service.Call(t.Context(), tool, b.ID)
				if res.OK || res.Data != nil || res.Error != want {
					t.Fatal(change, res)
				}
			}
			if r.calls != 5 {
				t.Fatal("stale context", r.calls)
			}
		})
	}
}

func TestNoPermissionCache(t *testing.T) {
	p, _ := profile.New(profile.Accountant)
	b := p.Bases[0]
	r := &stub{current: domain.Info{Database: domain.Database{API: "1.0", Revision: "same"}, User: b.User, Instance: b.Instance, Operations: []string{"metadata.search"}}}
	service := New(p, r)
	before := service.Call(t.Context(), Permissions, b.ID).Data.(map[string]any)
	r.current.Operations = []string{}
	after := service.Call(t.Context(), Permissions, b.ID).Data.(map[string]any)
	if before["operations"].([]string)[0] != "metadata.search" || len(after["operations"].([]string)) != 0 || r.calls != 2 {
		t.Fatal(before, after)
	}
}
