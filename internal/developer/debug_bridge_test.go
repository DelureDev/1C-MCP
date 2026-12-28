package developer

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"onec-mcp/internal/domain"
)

func TestDebugBridgeGenerationAuthentication(t *testing.T) {
	tkt := debugTicket{Secret: domain.CallID(), Request: domain.CallID(), Workspace: "demo", Revision: strings.Repeat("a", 64), Lease: 20}
	for _, which := range []string{"same", "secret", "generation", "revision", "sources", "lease"} {
		t.Run(which, func(t *testing.T) {
			offered := tkt
			switch which {
			case "secret":
				offered.Secret = domain.CallID()
			case "generation":
				offered.Request = domain.CallID()
			case "revision":
				offered.Revision = strings.Repeat("b", 64)
			case "sources":
				offered.Sources = []debugSource{{ID: "different"}}
			case "lease":
				offered.Lease++
			}
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			owner := make(chan error, 1)
			go func() { owner <- debugHandshake(a, tkt, true) }()
			err := debugHandshake(b, offered, false)
			result := <-owner
			if (err == nil) != (which == "same") || (result == nil) != (which == "same") {
				t.Fatalf("owner %v caller %v", result, err)
			}
			if which != "same" {
				return
			}
			sent := make(chan error, 1)
			go func() {
				sent <- sendDebug(b, debugCommand{"dev_debug_breakpoints", &DebugInput{Session: domain.CallID(), Breakpoints: []LineBreakpoint{}}})
			}()
			var q debugCommand
			must(t, a.SetDeadline(time.Now().Add(2*time.Second)))
			must(t, readDebug(a, &q))
			must(t, <-sent)
			if q.Method != "dev_debug_breakpoints" || q.Args == nil || q.Args.Breakpoints == nil || len(q.Args.Breakpoints) != 0 {
				t.Fatal("clear instruction was lost")
			}
		})
	}
}

func TestDebugBridgeFraming(t *testing.T) {
	if sendDebug(io.Discard, strings.Repeat("a", debugMaxFrame)) == nil {
		t.Fatal("oversized frame written")
	}
	for _, val := range []string{"", `{}{}`, `{"Method":"dev_debug_open","path":"other"}`, `{"Method":"dev_debug_locals","Args":{"expression":"read"}}`, `{"Method":1234}`} {
		var buf bytes.Buffer
		must(t, binary.Write(&buf, binary.BigEndian, uint32(len(val))))
		buf.WriteString(val)
		if readDebug(&buf, &debugCommand{}) == nil {
			t.Fatal("malformed frame admitted")
		}
	}
	for _, n := range []uint32{1, 100, debugMaxFrame + 1, ^uint32(0)} {
		var buf bytes.Buffer
		must(t, binary.Write(&buf, binary.BigEndian, n))
		if readDebug(&buf, &debugCommand{}) == nil {
			t.Fatal("truncated or oversized frame admitted")
		}
	}
}
func TestDebugBridgeDoesNotDiscloseTicket(t *testing.T) {
	ticket := debugTicket{Secret: domain.CallID(), Request: domain.CallID()}
	c, other := net.Pipe()
	defer c.Close()
	defer other.Close()
	done := make(chan error, 1)
	go func() { done <- debugHandshake(c, ticket, false) }()
	msg := make([]byte, 32)
	for range 2 {
		if _, err := io.ReadFull(other, msg); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(msg, []byte(ticket.Secret[:16])) || bytes.Contains(msg, []byte(ticket.Request[:16])) {
			t.Fatal("sensitive prefix sent")
		}
		// Mirroring the client's challenge and MAC cannot authenticate as owner.
		if _, err := other.Write(msg); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err == nil {
		t.Fatal("reflected client proof accepted")
	}
}
