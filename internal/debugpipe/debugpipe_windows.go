//go:build windows

package debugpipe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type listener struct {
	mu         sync.Mutex
	acceptMu   sync.Mutex
	name       string
	path       *uint16
	sd         *windows.SECURITY_DESCRIPTOR
	handle     windows.Handle
	connecting bool
	closed     bool
}

// Listen reserves a local named pipe for the current Windows user. The first
// instance flag rejects existing pipes, including ones created by another host.
func Listen(id string) (net.Listener, error) {
	name, err := pipeName(id)
	if err != nil {
		return nil, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("debugpipe: current user: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, fmt.Errorf("debugpipe: security descriptor: %w", err)
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	l := &listener{name: name, path: path, sd: sd}
	l.handle, err = l.create(true)
	if err != nil {
		return nil, fmt.Errorf("debugpipe: listen: %w", err)
	}
	return l, nil
}

func (l *listener) create(first bool) (windows.Handle, error) {
	flags := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		flags |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: l.sd}
	return windows.CreateNamedPipe(l.path, flags,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		windows.PIPE_UNLIMITED_INSTANCES, 65536, 65536, 0, &sa)
}

func (l *listener) Addr() net.Addr { return address(l.name) }

func (l *listener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return net.ErrClosed
	}
	l.closed = true
	if l.connecting {
		// Accept owns the OVERLAPPED storage and closes the handle after completion.
		// CancelIoEx is safe even if the operation completed just before this call.
		_ = windows.CancelIoEx(l.handle, nil)
		return nil
	}
	return windows.CloseHandle(l.handle)
}

func (l *listener) Accept() (net.Conn, error) {
	l.acceptMu.Lock()
	defer l.acceptMu.Unlock()
	for {
		c, err := l.accept()
		if errors.Is(err, windows.ERROR_NO_DATA) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
			continue
		}
		return c, err
	}
}

func (l *listener) accept() (net.Conn, error) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, net.ErrClosed
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		l.mu.Unlock()
		return nil, err
	}
	defer windows.CloseHandle(event)
	ov := windows.Overlapped{HEvent: event}
	var pin runtime.Pinner
	pin.Pin(&ov)
	defer pin.Unpin()
	h := l.handle
	l.connecting = true
	err = windows.ConnectNamedPipe(h, &ov)
	l.mu.Unlock()
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		var transferred uint32
		err = windows.GetOverlappedResult(h, &ov, &transferred, true)
	} else if errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		err = nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.connecting = false
	if l.closed {
		_ = windows.CloseHandle(h)
		return nil, net.ErrClosed
	}
	if err != nil {
		// A client can disconnect before Accept runs. Keep the listener usable.
		_ = windows.DisconnectNamedPipe(h)
		return nil, fmt.Errorf("debugpipe: accept: %w", err)
	}
	// Always reserve the next instance before releasing this one. This keeps the
	// pipe name continuously owned for the lifetime of the listener.
	next, err := l.create(false)
	if err != nil {
		_ = windows.DisconnectNamedPipe(h)
		return nil, fmt.Errorf("debugpipe: next instance: %w", err)
	}
	l.handle = next
	return wrap(h, l.name)
}

// Dial connects only to the local pipe namespace. Anonymous SQOS prevents the
// server from impersonating the caller. Waiting for a free instance is bounded
// by ctx, without leaving a blocked OS call or helper goroutine behind.
func Dial(ctx context.Context, id string) (net.Conn, error) {
	name, err := pipeName(id)
	if err != nil {
		return nil, err
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE,
			0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS, 0)
		if err == nil {
			if err := ctx.Err(); err != nil {
				windows.CloseHandle(h)
				return nil, err
			}
			return wrap(h, name)
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) && !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, fmt.Errorf("debugpipe: dial: %w", err)
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Go 1.26's os.File.Read and Write both change the same file offset on
// overlapped Windows pipes, even though a pipe is not seekable. Use separate
// OVERLAPPED operations so a blocked write never prevents a concurrent read.
type conn struct {
	handle         windows.Handle
	addr           net.Addr
	cleanup        runtime.Cleanup
	mu             sync.Mutex
	closed         bool
	wait           sync.WaitGroup
	reader, writer direction
}

// serial orders callers in one direction. conn.mu protects everything else.
type direction struct {
	serial   sync.Mutex
	deadline time.Time
	pending  *operation
}

type operation struct {
	ov      windows.Overlapped
	timer   *time.Timer
	aborted error
}

func wrap(h windows.Handle, name string) (net.Conn, error) {
	c := &conn{handle: h, addr: address(name)}
	c.cleanup = runtime.AddCleanup(c, func(h windows.Handle) { _ = windows.CloseHandle(h) }, h)
	return c, nil
}

func (c *conn) LocalAddr() net.Addr  { return c.addr }
func (c *conn) RemoteAddr() net.Addr { return c.addr }

var _ net.Listener = (*listener)(nil)
var _ net.Conn = (*conn)(nil)

func (c *conn) Read(p []byte) (int, error) {
	c.reader.serial.Lock()
	defer c.reader.serial.Unlock()
	n, err := c.transfer(&c.reader, p)
	if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_HANDLE_EOF) {
		return n, io.EOF
	}
	return n, err
}

func (c *conn) Write(p []byte) (int, error) {
	c.writer.serial.Lock()
	defer c.writer.serial.Unlock()
	total := 0
	for {
		n, err := c.transfer(&c.writer, p[total:])
		total += n
		if err != nil || total == len(p) {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
}

// Submit while holding mu so Close and deadlines cannot miss a pending
// operation. Never wait for completion under that lock.
func (c *conn) transfer(d *direction, p []byte) (int, error) {
	defer runtime.KeepAlive(c)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	if !d.deadline.IsZero() && !d.deadline.After(time.Now()) {
		c.mu.Unlock()
		return 0, os.ErrDeadlineExceeded
	}
	if len(p) == 0 {
		c.mu.Unlock()
		return 0, nil
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		c.mu.Unlock()
		return 0, err
	}
	defer windows.CloseHandle(event)
	op := &operation{ov: windows.Overlapped{HEvent: event}}
	p = p[:min(len(p), 1<<30)]
	var pin runtime.Pinner
	pin.Pin(&p[0])
	pin.Pin(&op.ov)
	defer pin.Unpin()
	var n uint32
	if d == &c.reader {
		err = windows.ReadFile(c.handle, p, &n, &op.ov)
	} else {
		err = windows.WriteFile(c.handle, p, &n, &op.ov)
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		c.mu.Unlock()
		return int(n), err
	}
	d.pending = op
	c.wait.Add(1)
	c.arm(d)
	c.mu.Unlock()
	// CancelIoEx only submits a cancellation. The buffer, OVERLAPPED, event
	// and handle all stay alive until GetOverlappedResult has returned.
	err = windows.GetOverlappedResult(c.handle, &op.ov, &n, true)
	c.mu.Lock()
	if op.timer != nil {
		op.timer.Stop()
	}
	d.pending = nil
	if errors.Is(err, windows.ERROR_OPERATION_ABORTED) && op.aborted != nil {
		err = op.aborted
	}
	c.mu.Unlock()
	c.wait.Done()
	return int(n), err
}

func (c *conn) cancel(d *direction, reason error) {
	if op := d.pending; op != nil && op.aborted == nil {
		op.aborted = reason
		_ = windows.CancelIoEx(c.handle, &op.ov)
	}
}

func (c *conn) arm(d *direction) {
	op := d.pending
	if op == nil || op.aborted != nil {
		return
	}
	if op.timer != nil {
		op.timer.Stop()
		op.timer = nil
	}
	if d.deadline.IsZero() {
		return
	}
	due := time.Until(d.deadline)
	if due <= 0 {
		c.cancel(d, os.ErrDeadlineExceeded)
		return
	}
	op.timer = time.AfterFunc(due, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		// Stop can race with a callback that was already queued.
		if d.pending == op && !d.deadline.IsZero() && !d.deadline.After(time.Now()) {
			c.cancel(d, os.ErrDeadlineExceeded)
		}
	})
}

func (c *conn) setDeadline(t time.Time, dirs ...*direction) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	for _, d := range dirs {
		d.deadline = t
		c.arm(d)
	}
	return nil
}

func (c *conn) SetDeadline(t time.Time) error      { return c.setDeadline(t, &c.reader, &c.writer) }
func (c *conn) SetReadDeadline(t time.Time) error  { return c.setDeadline(t, &c.reader) }
func (c *conn) SetWriteDeadline(t time.Time) error { return c.setDeadline(t, &c.writer) }

func (c *conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return net.ErrClosed
	}
	c.closed = true
	c.cleanup.Stop()
	c.cancel(&c.reader, net.ErrClosed)
	c.cancel(&c.writer, net.ErrClosed)
	c.mu.Unlock()
	c.wait.Wait()
	return windows.CloseHandle(c.handle)
}
