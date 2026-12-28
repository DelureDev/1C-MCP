package developer

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"onec-mcp/internal/debugpipe"
)

// The owner of dbgs keeps the native debugger, its stop and its lease.
// Only typed debug commands cross this local link. Closing the pipe releases
// the exact target even when the MCP executable is terminated without notice.
type debugCommand struct {
	Method string
	Args   *DebugInput
}
type debugReply struct {
	Data  json.RawMessage
	Fault *fault
}

const debugMaxFrame = 256 << 10

func sendDebug(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil || len(data) > debugMaxFrame {
		return invalid
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(data)))
	_, err = io.Copy(w, io.MultiReader(bytes.NewReader(size[:]), bytes.NewReader(data)))
	return err
}
func readDebug(r io.Reader, dst any) error {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 || n > debugMaxFrame {
		return invalid
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return invalid
	}
	return nil
}

// Mutually authenticate this ticket generation without sending the ticket
// secret to a stale or substituted endpoint. Every connection has fresh nonces.
func debugHandshake(c net.Conn, t debugTicket, owner bool) error {
	if !requestID.MatchString(t.Secret) || !requestID.MatchString(t.Request) {
		return denied
	}
	if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	var local, remote [32]byte
	if _, err := rand.Read(local[:]); err != nil {
		return err
	}
	exchange := func(send, recv []byte) error {
		read := func() error { _, err := io.ReadFull(c, recv); return err }
		write := func() error { _, err := io.Copy(c, bytes.NewReader(send)); return err }
		if owner {
			if err := read(); err != nil {
				return err
			}
			return write()
		}
		if err := write(); err != nil {
			return err
		}
		return read()
	}
	if err := exchange(local[:], remote[:]); err != nil {
		return err
	}
	mac := func(side bool, a, b [32]byte) []byte {
		m := hmac.New(sha256.New, []byte(t.Secret))
		if side {
			m.Write([]byte("owner"))
		} else {
			m.Write([]byte("client"))
		}
		m.Write([]byte(hashJSON(t)))
		m.Write(a[:])
		m.Write(b[:])
		return m.Sum(nil)
	}
	var proof [32]byte
	if err := exchange(mac(owner, local, remote), proof[:]); err != nil {
		return err
	}
	if !hmac.Equal(proof[:], mac(!owner, remote, local)) {
		return denied
	}
	return c.SetDeadline(time.Time{})
}

// On the MCP side a connection is never replaced behind an existing stop.
// EOF is a delivery failure, not permission to replay a step.
type debugProxy struct {
	mu      sync.Mutex
	c       net.Conn
	request string
}

func (p *debugProxy) drop() {
	if p.c != nil {
		_ = p.c.Close()
	}
	p.c = nil
	p.request = ""
}
func (p *debugProxy) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.drop()
}
func (e *Engine) debugCall(ctx context.Context, op string, in Input) (any, *fault) {
	if !e.c.AllowDebug || !e.c.Personal || !slices.Contains(debugTools, op) {
		return nil, denied
	}
	p := &e.proxy
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil || e.ctx.Err() != nil {
		return nil, debugGone
	}
	t, f := e.ticket()
	if f != nil {
		p.drop()
		return nil, f
	}
	if t.Request != p.request {
		p.drop()
	}
	opening := p.c == nil
	if opening {
		if op != "dev_debug_open" {
			return nil, debugGone
		}
		dial, cancel := context.WithTimeout(ctx, 2*time.Second)
		client, err := debugpipe.Dial(dial, t.Request)
		cancel()
		if err != nil {
			return nil, debugUnavailable
		}
		if err = debugHandshake(client, t, false); err != nil {
			_ = client.Close()
			return nil, debugUnavailable
		}
		p.c = client
		p.request = t.Request
	}
	conn := p.c
	abort := func() { _ = conn.Close() }
	stop := context.AfterFunc(ctx, abort)
	shutdown := context.AfterFunc(e.ctx, abort)
	defer stop()
	defer shutdown()
	var r debugReply
	if conn.SetDeadline(time.Now().Add(20*time.Second)) != nil || sendDebug(conn, debugCommand{op, in.Debug}) != nil || readDebug(conn, &r) != nil {
		p.drop()
		if op == "dev_debug_detach" {
			return nil, debugReleaseFailed
		}
		return nil, debugGone
	}
	if op == "dev_debug_detach" || r.Fault != nil && (r.Fault.Code == debugGone.Code || r.Fault.Code == debugReleaseFailed.Code || opening || op == "dev_debug_open" && r.Fault.Code != debugBusy.Code) {
		p.drop()
	}
	if r.Fault != nil {
		// Resolve only the fixed local diagnostics. No arbitrary peer message
		// is passed through to the model.
		for _, known := range []*fault{debugGone, debugNotStopped, debugFailed, debugBusy, debugUnavailable, debugReleaseFailed, denied, invalid, quota} {
			if r.Fault.Code == known.Code {
				return nil, known
			}
		}
		return nil, debugFailed
	}
	if len(r.Data) == 0 || !json.Valid(r.Data) {
		p.drop()
		return nil, debugFailed
	}
	return r.Data, nil
}

type debugBridge struct {
	l              net.Listener
	cancel         context.CancelFunc
	wg             sync.WaitGroup
	active, failed atomic.Bool
	ticket         debugTicket
	engine         *Engine
}

func (e *Engine) startDebugBridge(t debugTicket) (*debugBridge, error) {
	l, err := debugpipe.Listen(t.Request)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(e.ctx)
	h := &debugBridge{l: l, cancel: cancel, ticket: t, engine: e}
	h.wg.Add(1)
	go h.accept(ctx)
	return h, nil
}
func (h *debugBridge) stop() bool {
	h.cancel()
	_ = h.l.Close()
	h.wg.Wait()
	return !h.failed.Load()
}
func (h *debugBridge) accept(ctx context.Context) {
	defer h.wg.Done()
	slots := make(chan struct{}, 4)
	for {
		c, err := h.l.Accept()
		if err != nil {
			if ctx.Err() == nil {
				h.failed.Store(true)
				h.cancel()
			}
			return
		}
		select {
		case slots <- struct{}{}:
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				defer func() { <-slots }()
				h.serve(ctx, c)
			}()
		default:
			_ = c.Close()
		}
	}
}
func (h *debugBridge) serve(ctx context.Context, c net.Conn) {
	defer c.Close()
	shutdown := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer shutdown()
	if debugHandshake(c, h.ticket, true) != nil {
		return
	}
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	var first debugCommand
	if readDebug(c, &first) != nil || first.Method != "dev_debug_open" || first.Args != nil {
		return
	}
	if !h.active.CompareAndSwap(false, true) {
		_ = sendDebug(c, debugReply{Fault: debugBusy})
		return
	}
	defer h.active.Store(false)
	e := h.engine
	defer func() {
		if e.debug.close() != nil {
			h.failed.Store(true)
		}
	}()
	session, cancel := context.WithCancel(ctx)
	defer cancel()
	// A separate read detects parent death even during a pending wait or
	// variable read. Only one request may execute at any time.
	requests := make(chan debugCommand)
	go func() {
		defer cancel()
		for {
			var q debugCommand
			if readDebug(c, &q) != nil {
				return
			}
			select {
			case requests <- q:
			case <-session.Done():
				return
			}
		}
	}()
	for q := first; ; {
		_ = c.SetReadDeadline(time.Now().Add(time.Duration(h.ticket.Lease+20) * time.Second))
		if !slices.Contains(debugTools, q.Method) || !e.current() {
			return
		}
		t, f := e.ticket()
		if f != nil || hashJSON(t) != hashJSON(h.ticket) {
			return
		}
		v, f := e.nativeDebugCall(session, q.Method, Input{Target: e.c.Target, Debug: q.Args})
		if f == debugReleaseFailed {
			h.failed.Store(true)
		}
		out, err := json.Marshal(v)
		if err != nil || len(out) > debugMaxFrame-512 {
			out = nil
			f = quota
		}
		_ = c.SetWriteDeadline(time.Now().Add(4 * time.Second))
		if sendDebug(c, debugReply{Data: out, Fault: f}) != nil {
			return
		}
		if q.Method == "dev_debug_detach" || f == debugReleaseFailed || f == debugGone || q.Method == "dev_debug_open" && f != nil && f != debugBusy {
			return
		}
		select {
		case <-session.Done():
			return
		case q = <-requests:
		}
	}
}
