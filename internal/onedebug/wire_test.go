package onedebug

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTransportRejectsRedirectsMalformedAndOversizedResponses(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"redirect", "", 302},
		{"missing discovery", "", 200},
		{"empty discovery", " \r\n ", 200},
		{"trailing text", response("") + "junk", 200},
		{"wrong namespace", `<response xmlns="urn:not-onec"><result>registered</result></response>`, 200},
		{"malformed", `<response>`, 200},
		{"trailing document", response("") + response(""), 200},
		{"oversized", strings.Repeat("x", maxResponse+1), 200},
		{"server error", "do not reveal server credentials", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "http://example.invalid:1550/")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer s.Close()
			c, e := New(Config{Endpoint: s.URL, InfoBaseAlias: "DefAlias", Modules: []Module{approvedModule()}})
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close(context.Background())
			_, e = c.call(context.Background(), "getDbgTargets")
			if e == nil {
				t.Fatal("response accepted")
			}
			if strings.Contains(e.Error(), "credentials") {
				t.Fatal("raw server response leaked")
			}
		})
	}
}
func TestCleanupSurvivesCancellationAndReportsFailures(t *testing.T) {
	b := newBroker(t)
	c := connected(t, b)
	attach(t, c)
	b.mu.Lock()
	b.fail = "setBreakpoints"
	b.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := c.Close(ctx)
	if e == nil || !strings.Contains(e.Error(), "setBreakpoints") {
		t.Fatalf("cleanup failure missing: %v", e)
	}
	commands, _ := b.snapshot()
	if commands[len(commands)-1] != "detachDebugUI" {
		t.Fatalf("cleanup stopped after error: %v", commands)
	}
	if e2 := c.Close(ctx); e2 != e {
		t.Fatal("cleanup error was not retained")
	}
}
func TestUnselectedEventsAreNotExposed(t *testing.T) {
	b := newBroker(t)
	c := connected(t, b)
	attach(t, c)
	b.queue(strings.ReplaceAll(stopXML(objectID), targetID, objectID))
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	_, e := c.Poll(ctx)
	if e != context.DeadlineExceeded {
		t.Fatalf("foreign event surfaced: %v", e)
	}
	if _, e = c.Stack(context.Background()); e != ErrNotStopped {
		t.Fatal("foreign stop changed selected target state")
	}
}
func TestBreakpointXMLNamespacesAndEscaping(t *testing.T) {
	b := newBroker(t)
	m := approvedModule()
	m.Type = "ExtensionModule"
	m.ExtensionName = "Extension<&>"
	c, e := New(Config{Endpoint: b.server.URL, InfoBaseAlias: "DefAlias", Modules: []Module{m}})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close(context.Background())
	if e = c.Connect(context.Background()); e != nil {
		t.Fatal(e)
	}
	attach(t, c)
	if e = c.SetBreakpoints(context.Background(), []Breakpoint{{Module: m, Line: 12}}); e != nil {
		t.Fatal(e)
	}
	commands, bodies := b.snapshot()
	for i, cmd := range commands {
		if cmd != "setBreakpoints" {
			continue
		}
		body := bodies[i]
		for _, want := range []string{reqNS, bpNS, baseNS, "Extension&lt;&amp;&gt;", "<line xmlns=", "<continueExecution xmlns="} {
			if !strings.Contains(body, want) {
				t.Errorf("missing namespace/escaped field %q", want)
			}
		}
	}
}
