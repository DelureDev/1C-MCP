package demo

import (
	"sync"
	"sync/atomic"
	"testing"

	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
)

func TestLazyParallelIsolation(t *testing.T) {
	p, _ := profile.New(profile.Analyst)
	var hits atomic.Int32
	r := New(p.Persona, func(string, string, string) { hits.Add(1) })
	defer r.Close()
	s := app.New(p, r)
	if res := s.Call(t.Context(), app.List, ""); !res.OK || len(r.servers) != 0 {
		t.Fatal(res)
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			base := p.Bases[i%2].ID
			if res := s.Call(t.Context(), app.Info, base); !res.OK || res.Base != base {
				t.Error(res)
			}
		})
	}
	wg.Wait()
	if hits.Load() != 20 || len(r.servers) != 2 {
		t.Fatal(hits.Load(), len(r.servers))
	}
}

func TestMockChecksPersonaIndependently(t *testing.T) {
	r := New(profile.Accountant, nil)
	defer r.Close()
	if _, err := r.Info(t.Context(), "demo_ut", domain.CallID()); err != domain.Denied {
		t.Fatal(err)
	}
	if _, err := r.Info(t.Context(), "demo_bp", domain.CallID()); err != nil {
		t.Fatal(err)
	}
}
