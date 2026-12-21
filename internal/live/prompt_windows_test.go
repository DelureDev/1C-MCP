//go:build windows

package live

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Exercise the actual console handles in an isolated, non-UTF-8 console. No
// credentials or external connections are used, including on the child side.
func TestPromptCyrillicConsole(t *testing.T) {
	const marker = "test-1c-private-console"
	const login = "Проверка"
	const password = "Тест42!"
	if os.Args[len(os.Args)-1] == marker {
		if windows.SetConsoleCP(866) != nil || windows.SetConsoleOutputCP(866) != nil {
			os.Exit(2)
		}
		got, err := Prompt()
		if err != nil || got.Login != login || got.Password != password {
			os.Exit(3)
		}
		os.Exit(0)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	input, send, err := os.Pipe()
	check(err)
	defer input.Close()
	defer send.Close()
	recv, output, err := os.Pipe()
	check(err)
	defer recv.Close()
	defer output.Close()
	var console windows.Handle
	check(windows.CreatePseudoConsole(windows.Coord{X: 120, Y: 20}, windows.Handle(input.Fd()), windows.Handle(output.Fd()), 0, &console))
	input.Close()
	output.Close()
	transcript := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		for phase := 0; ; {
			var b [2048]byte
			n, e := recv.Read(b[:])
			buf.Write(b[:n])
			if e != nil {
				break
			}
			if phase == 0 && strings.Contains(buf.String(), "Логин 1С:") {
				_, _ = io.WriteString(send, login+"\r")
				phase++
			} else if phase == 1 && strings.Contains(buf.String(), "Пароль 1С:") {
				_, _ = io.WriteString(send, password+"\r")
				phase++
			}
		}
		transcript <- buf.String()
	}()
	defer func() {
		if console != 0 {
			windows.ClosePseudoConsole(console)
		}
	}()
	attrs, err := windows.NewProcThreadAttributeList(1)
	check(err)
	defer attrs.Delete()
	// The pseudoconsole attribute takes the HPCON value, not its address.
	check(attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)))
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.ProcThreadAttributeList = attrs.List()
	exe, err := os.Executable()
	check(err)
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "-test.run=^TestPromptCyrillicConsole$", "--", marker}))
	check(err)
	var pi windows.ProcessInformation
	check(windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &pi))
	defer windows.CloseHandle(pi.Thread)
	defer windows.CloseHandle(pi.Process)
	status, err := windows.WaitForSingleObject(pi.Process, 10000)
	check(err)
	if status != windows.WAIT_OBJECT_0 {
		t.Fatal("login or password prompt did not arrive in Cyrillic")
	}
	var exit uint32
	check(windows.GetExitCodeProcess(pi.Process, &exit))
	windows.ClosePseudoConsole(console)
	console = 0
	if text := <-transcript; exit != 0 || strings.Contains(text, password) || !strings.Contains(text, login) {
		t.Fatalf("unexpected console input or echo, child exit %d", exit)
	}
}
