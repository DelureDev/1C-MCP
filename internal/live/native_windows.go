//go:build windows

package live

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

type NativeStore struct{}
type credential struct {
	Flags, Type     uint32
	Target, Comment *uint16
	Written         syscall.Filetime
	Size            uint32
	Blob            *byte
	Persist, Count  uint32
	Attributes      uintptr
	Alias, User     *uint16
}

var adv = windows.NewLazySystemDLL("advapi32.dll")
var writeCred = adv.NewProc("CredWriteW")
var readCred = adv.NewProc("CredReadW")
var freeCred = adv.NewProc("CredFree")
var vaultError = errors.New("хранилище учетных данных Windows недоступно")

func (NativeStore) Write(target string, s Secret) error {
	b := encodeSecret(s)
	defer clear(b)
	if len(b) > 2560 {
		return vaultError
	}
	t, e := windows.UTF16PtrFromString(target)
	if e != nil {
		return vaultError
	}
	c := credential{Type: 1, Target: t, Size: uint32(len(b)), Blob: &b[0], Persist: 2}
	ok, _, _ := writeCred.Call(uintptr(unsafe.Pointer(&c)), 0)
	if ok == 0 {
		return vaultError
	}
	return nil
}
func (NativeStore) Read(target string) (Secret, error) {
	t, e := windows.UTF16PtrFromString(target)
	if e != nil {
		return Secret{}, vaultError
	}
	var c *credential
	ok, _, _ := readCred.Call(uintptr(unsafe.Pointer(t)), 1, 0, uintptr(unsafe.Pointer(&c)))
	if ok == 0 {
		return Secret{}, vaultError
	}
	defer freeCred.Call(uintptr(unsafe.Pointer(c)))
	if c.Blob == nil || c.Size == 0 || c.Size > 2560 {
		return Secret{}, vaultError
	}
	var s Secret
	if json.Unmarshal(unsafe.Slice(c.Blob, c.Size), &s) != nil || s.Login == "" || s.Password == "" {
		return Secret{}, vaultError
	}
	return s, nil
}

var consoleError = errors.New("для ввода логина и пароля 1С откройте интерактивную консоль Windows")

func Prompt() (Secret, error) {
	// CONIN$/CONOUT$ ensure credentials never come from pipes or MCP stdio.
	in, e := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if e != nil {
		return Secret{}, consoleError
	}
	defer in.Close()
	out, e := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if e != nil {
		return Secret{}, consoleError
	}
	defer out.Close()
	h := windows.Handle(in.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return Secret{}, consoleError
	}
	// Use the wide console API even when the shell runs with an OEM code page.
	// Changing the console code page would also affect the invoking shell.
	write := func(s string) error {
		buf := utf16.Encode([]rune(s))
		var n uint32
		if windows.WriteConsole(windows.Handle(out.Fd()), &buf[0], uint32(len(buf)), &n, nil) != nil || n != uint32(len(buf)) {
			return consoleError
		}
		return nil
	}
	read := func(prompt string) (string, error) {
		if write(prompt) != nil {
			return "", consoleError
		}
		var buf [2562]uint16
		defer clear(buf[:])
		var n uint32
		if windows.ReadConsole(h, &buf[0], uint32(len(buf)), &n, nil) != nil || n == 0 || buf[n-1] != '\n' {
			return "", consoleError
		}
		return strings.TrimSuffix(string(utf16.Decode(buf[:n-1])), "\r"), nil
	}
	if mode&windows.ENABLE_LINE_INPUT == 0 {
		return Secret{}, consoleError
	}
	login, e := read("Логин 1С: ")
	if e != nil {
		return Secret{}, consoleError
	}
	if windows.SetConsoleMode(h, mode&^windows.ENABLE_ECHO_INPUT) != nil {
		return Secret{}, consoleError
	}
	defer windows.SetConsoleMode(h, mode)
	password, e := read("Пароль 1С: ")
	_ = write("\r\n")
	if e != nil || login == "" || password == "" || strings.ContainsAny(login, ":\r\n\x00") || strings.ContainsAny(password, "\r\n\x00") {
		return Secret{}, consoleError
	}
	return Secret{login, password}, nil
}
