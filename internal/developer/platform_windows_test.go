package developer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestDesignerIdentity(t *testing.T) {
	dir := fixtureDir(t)
	bogus := filepath.Join(dir, "1cv8.exe")
	must(t, os.WriteFile(bogus, []byte("not an installation"), 0600))
	if _, e := Discover(bogus); e == nil || e.Code != "PLATFORM_UNAVAILABLE" {
		t.Fatalf("untrusted exe: %v", e)
	}
	if _, e := Discover("1cv8.exe"); e == nil {
		t.Fatal("searched current directory")
	}
	if p := os.Getenv("ONECMCP_TEST_DESIGNER"); p != "" {
		got, f := Discover(p)
		if f != nil || got.Exe != p || !buildVersion.MatchString(got.Version) || !digestKey.MatchString(got.SHA) {
			t.Fatalf("trusted installation: %+v %v", got, f)
		}
		t.Logf("verified x64 Designer %s", got.Version)
	}
}

// This helper executable stands in for a platform process which creates a
// long-lived child. It communicates only through the temporary test directory.
func TestProcessTreeHelper(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	switch os.Args[len(os.Args)-1] {
	case "wide path проба":
		if os.Getenv("DEV_TEST_NOT_INHERITED") != "" {
			os.Exit(54)
		}
		os.Exit(37)
	case "wait":
		child := exec.Command(os.Args[0], "-test.run=^TestProcessTreeHelper$", "--", "child")
		child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		if child.Start() != nil {
			os.Exit(31)
		}
		time.Sleep(40 * time.Second)
	case "child":
		name, _ := windows.UTF16PtrFromString("held")
		h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.CREATE_NEW, 0, 0)
		if err != nil {
			os.Exit(32)
		}
		defer windows.CloseHandle(h)
		must(t, os.WriteFile("ready", []byte("ready"), 0600))
		time.Sleep(40 * time.Second)
	}
}

func TestWindowsProcessQuotesAndCleansUp(t *testing.T) {
	t.Setenv("DEV_TEST_NOT_INHERITED", "private")
	exe, e := os.Executable()
	must(t, e)
	dir := fixtureDir(t)
	args := []string{"-test.run=^TestProcessTreeHelper$", "--", "wide path проба"}
	rc, e := runProcess(t.Context(), exe, args, dir)
	if rc != 37 || e != nil {
		t.Fatalf("argv/environment/exit %d %v", rc, e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	args[2] = "wait"
	end := make(chan error, 1)
	go func() { _, e := runProcess(ctx, exe, args, dir); end <- e }()
	for {
		if _, e := os.Stat(filepath.Join(dir, "ready")); e == nil {
			break
		}
		select {
		case done := <-end:
			t.Fatalf("helper stopped: %v", done)
		case <-ctx.Done():
			t.Fatal("child did not start")
		case <-time.After(25 * time.Millisecond):
		}
	}
	held := filepath.Join(dir, "held")
	if f, e := os.Open(held); e == nil {
		f.Close()
		t.Fatal("child did not hold test file")
	}
	cancel()
	if err := <-end; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		if f, e := os.Open(held); e == nil {
			f.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("descendant survived job cancellation")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDirectoryACLAndEnvironment(t *testing.T) {
	dir := filepath.Join(fixtureDir(t), "частная папка")
	me, e := principal()
	must(t, e)
	must(t, privateDirectory(dir, me))
	sd, e := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	must(t, e)
	// Windows may render a well-known account using an SDDL alias such as
	// LA. Normalize both descriptors and check the complete protected DACL.
	user, e := windows.GetCurrentProcessToken().GetTokenUser()
	must(t, e)
	want, e := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;FA;;;SY)")
	must(t, e)
	if acl := sd.String(); acl == "" || acl != want.String() {
		t.Fatalf("unexpected access control: %s, expected %s", acl, want.String())
	}
}
