//go:build windows

package debugpipe

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func newID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
func newListener(t *testing.T) (net.Listener, string) {
	t.Helper()
	id := newID(t)
	l, err := Listen(id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, id
}
func pair(t *testing.T, l net.Listener, id string) (net.Conn, net.Conn) {
	t.Helper()
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result, 1)
	go func() { c, err := l.Accept(); ch <- result{c, err} }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := Dial(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatal(r.err)
		}
		t.Cleanup(func() { r.c.Close() })
		c.SetDeadline(time.Now().Add(5 * time.Second))
		r.c.SetDeadline(time.Now().Add(5 * time.Second))
		return c, r.c
	case <-ctx.Done():
		t.Fatal("Accept did not return")
		return nil, nil
	}
}
func TestStreamReconnectAndDuplicate(t *testing.T) {
	l, id := newListener(t)
	if duplicate, err := Listen(id); err == nil {
		duplicate.Close()
		t.Fatal("duplicate listener accepted")
	}
	for n := 0; n < 3; n++ {
		c, s := pair(t, l, id)
		payload := bytes.Repeat([]byte("stream\x00payload"), 40000)
		done := make(chan error, 1)
		go func() { _, err := c.Write(payload); done <- err }()
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(s, got); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatal("stream corruption")
		}
		if _, err := s.Write([]byte("ok")); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(c, got[:2]); err != nil || string(got[:2]) != "ok" {
			t.Fatalf("response %q: %v", got[:2], err)
		}
		c.Close()
		if _, err := s.Read(got[:1]); !errors.Is(err, io.EOF) {
			t.Fatalf("peer close: %v", err)
		}
		s.Close()
	}
}
func TestAcceptCloseAndDialCancellation(t *testing.T) {
	l, id := newListener(t)
	done := make(chan error, 1)
	go func() { _, err := l.Accept(); done <- err }()
	time.Sleep(20 * time.Millisecond)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("Accept close: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Accept stuck")
	}
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Accept after close: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if c, err := Dial(ctx, id); !errors.Is(err, context.DeadlineExceeded) {
		if c != nil {
			c.Close()
		}
		t.Fatalf("Dial missing: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if _, err := Dial(ctx2, newID(t)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}
func TestDeadlineAndCloseUnblock(t *testing.T) {
	l, id := newListener(t)
	c, s := pair(t, l, id)
	c.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read deadline: %v", err)
	}
	c.SetReadDeadline(time.Time{})
	go s.Write([]byte("a"))
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
		t.Fatalf("deadline reset: %v", err)
	}
	c.SetWriteDeadline(time.Now().Add(30 * time.Millisecond))
	if _, err := c.Write(make([]byte, 8<<20)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write deadline: %v", err)
	}
	c.SetWriteDeadline(time.Time{})
	done := make(chan error, 2)
	go func() { _, err := c.Read(make([]byte, 1)); done <- err }()
	go func() { _, err := c.Write(make([]byte, 8<<20)); done <- err }()
	time.Sleep(20 * time.Millisecond)
	c.Close()
	for n := 0; n < 2; n++ {
		select {
		case err := <-done:
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("blocked IO close: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("Close did not unblock IO")
		}
	}
}
func TestConcurrentStream(t *testing.T) {
	l, id := newListener(t)
	c, s := pair(t, l, id)
	const count = 32
	var writers sync.WaitGroup
	for i := 0; i < count; i++ {
		writers.Add(1)
		go func() {
			defer writers.Done()
			if _, err := c.Write(bytes.Repeat([]byte{1}, 1024)); err != nil {
				t.Error(err)
			}
		}()
	}
	got := make([]byte, count*1024)
	if _, err := io.ReadFull(s, got); err != nil {
		t.Fatal(err)
	}
	writers.Wait()
	var readers sync.WaitGroup
	for i := 0; i < count; i++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			if _, err := io.ReadFull(c, make([]byte, 1024)); err != nil {
				t.Error(err)
			}
		}()
	}
	if _, err := s.Write(got); err != nil {
		t.Fatal(err)
	}
	readers.Wait()
}
func TestBusyDialCancellation(t *testing.T) {
	l, id := newListener(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, err := Dial(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel2()
	if c2, err := Dial(ctx2, id); !errors.Is(err, context.DeadlineExceeded) {
		if c2 != nil {
			c2.Close()
		}
		t.Fatalf("busy cancellation: %v", err)
	}
	l.Close()
}
func TestStaleClientAndRepeatedShutdown(t *testing.T) {
	baseline := runtime.NumGoroutine()
	for i := 0; i < 30; i++ {
		l, id := newListener(t)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		c, err := Dial(ctx, id)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		// An early disconnected client must not poison later accepts.
		c, s := pair(t, l, id)
		c.Close()
		s.Close()
		l.Close()
	}
	if got := runtime.NumGoroutine(); got > baseline+3 {
		t.Fatalf("goroutines grew: %d -> %d", baseline, got)
	}
}
func TestSecurityDescriptor(t *testing.T) {
	l, _ := newListener(t)
	wl := l.(*listener)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	expected := "D:P(A;;GA;;;" + user.User.Sid.String() + ")"
	sd, err := windows.SecurityDescriptorFromString(expected)
	if err != nil {
		t.Fatal(err)
	}
	if wl.sd.String() != sd.String() {
		t.Fatalf("unexpected descriptor: %s", wl.sd.String())
	}

	actual, err := windows.GetSecurityInfo(wl.handle, windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := actual.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("DACL is not protected")
	}
	acl, _, err := actual.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if acl == nil || acl.AceCount != 1 {
		t.Fatalf("expected one explicit user ACE: %s", actual.String())
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !sid.Equals(user.User.Sid) {
		t.Fatalf("wrong user ACE: %s", actual.String())
	}
	if wl.Addr().Network() != "debugpipe" {
		t.Fatal("unexpected network")
	}
}

func TestPendingDeadlineUpdate(t *testing.T) {
	l, id := newListener(t)
	c, _ := pair(t, l, id)
	c.SetReadDeadline(time.Time{})
	done := make(chan error, 1)
	go func() { _, err := c.Read(make([]byte, 1)); done <- err }()
	time.Sleep(10 * time.Millisecond)
	if err := c.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("pending deadline: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("deadline did not unblock pending read")
	}
}
func TestConcurrentAcceptShutdown(t *testing.T) {
	l, _ := newListener(t)
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() { _, err := l.Accept(); done <- err }()
	}
	time.Sleep(10 * time.Millisecond)
	l.Close()
	for i := 0; i < 8; i++ {
		select {
		case err := <-done:
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("Accept close: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("queued Accept stuck")
		}
	}
}
func TestListenerCloseKeepsAcceptedConnection(t *testing.T) {
	l, id := newListener(t)
	c, s := pair(t, l, id)
	l.Close()
	go s.Write([]byte("x"))
	p := make([]byte, 1)
	if _, err := io.ReadFull(c, p); err != nil || p[0] != 'x' {
		t.Fatalf("accepted connection affected by listener close: %v", err)
	}
}

func TestFullDuplex(t *testing.T) {
	l, id := newListener(t)
	a, b := pair(t, l, id)
	// Both streams exceed the pipe quota. A shared lock for read and write
	// would deadlock when both writes start first.
	left := bytes.Repeat([]byte("left\x00"), 80000)
	right := bytes.Repeat([]byte("right\x00"), 86000)
	done := make(chan error, 4)
	write := func(c net.Conn, payload []byte) {
		n, err := c.Write(payload)
		if err == nil && n != len(payload) {
			err = io.ErrShortWrite
		}
		done <- err
	}
	read := func(c net.Conn, expected []byte) {
		got := make([]byte, len(expected))
		_, err := io.ReadFull(c, got)
		if err == nil && !bytes.Equal(got, expected) {
			err = errors.New("duplex stream corruption")
		}
		done <- err
	}
	go write(a, left)
	go write(b, right)
	go read(a, right)
	go read(b, left)
	for range 4 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func TestCancelOneDirection(t *testing.T) {
	l, id := newListener(t)
	a, b := pair(t, l, id)
	done := make(chan error, 1)
	go func() { _, err := a.Write(make([]byte, 2<<20)); done <- err }()
	if _, err := io.ReadFull(b, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if err := a.SetWriteDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	go func() { _, err := b.Write([]byte("x")); done <- err }()
	v := make([]byte, 1)
	if _, err := io.ReadFull(a, v); err != nil || v[0] != 'x' {
		t.Fatalf("read affected by write deadline: %v, %v", err, v)
	}
	first, second := <-done, <-done
	if first == nil {
		first, second = second, first
	}
	if !errors.Is(first, os.ErrDeadlineExceeded) || second != nil {
		t.Fatalf("timed write and independent reply: %v, %v", first, second)
	}
	if err := a.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Read(v); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expired read: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{a.SetDeadline(time.Time{}), a.SetReadDeadline(time.Time{}), a.SetWriteDeadline(time.Time{}), a.Close()} {
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("after close: %v", err)
		}
	}
}

// The MCP server and its owner are independent processes. A same-process
// test cannot exercise peer EOF when the other process exits without Close.
func TestPipeProcessExit(t *testing.T) {
	if len(os.Args) >= 3 && os.Args[len(os.Args)-2] == "--pipe-child" {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		c, err := Dial(ctx, os.Args[len(os.Args)-1])
		if err != nil {
			t.Fatal(err)
		}
		if err = c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		v := make([]byte, 192<<10)
		if _, err = io.ReadFull(c, v); err != nil || !bytes.Equal(v, bytes.Repeat([]byte{0x73}, len(v))) {
			t.Fatal("incomplete server frame", err)
		}
		if _, err = c.Write(v); err != nil {
			t.Fatal(err)
		}
		if _, err = io.ReadFull(c, v[:1]); err != nil || v[0] != 0x42 {
			t.Fatal("missing ack", err)
		}
		// In the child only, intentionally bypass Go cleanups.
		os.Exit(0)
	}
	l, id := newListener(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPipeProcessExit$", "--", "--pipe-child", id)
	var log bytes.Buffer
	cmd.Stdout = &log
	cmd.Stderr = &log
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// EOF can arrive a little before the process handle becomes signalled.
	// Wait for its own exit before the deferred context cancellation.
	defer func() {
		if e := cmd.Wait(); e != nil {
			t.Errorf("child: %v %s", e, log.Bytes())
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	frame := bytes.Repeat([]byte{0x73}, 192<<10)
	if _, err = c.Write(frame); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(frame))
	if _, err = io.ReadFull(c, got); err != nil || !bytes.Equal(got, frame) {
		t.Fatal("incomplete client frame", err)
	}
	if _, err = c.Write([]byte{0x42}); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Read(got[:1]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("child exit: %d bytes, %v", n, err)
	}
}
