//go:build windows

package live

import (
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"onec-mcp/internal/domain"
)

func TestWindowsStoreRoundTrip(t *testing.T) {
	if os.Getenv("ONECMCP_TEST_VAULT") != "1" {
		t.Skip("opt-in test of a disposable synthetic credential")
	}
	target := "onec-mcp/test/" + domain.CallID()
	address, err := windows.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	store := NativeStore{}
	testValue := Secret{"Демо-" + domain.CallID(), domain.CallID()}
	if err := store.Write(target, testValue); err != nil {
		t.Fatal(err)
	}
	defer func() {
		deleted, _, _ := adv.NewProc("CredDeleteW").Call(uintptr(unsafe.Pointer(address)), 1, 0)
		if deleted == 0 {
			t.Errorf("could not clean up %s", target)
			return
		}
		if _, e := store.Read(target); e == nil {
			t.Error("disposable credential still present")
		}
	}()
	got, err := store.Read(target)
	if err != nil || got != testValue {
		t.Fatal("synthetic round trip failed")
	}
}
