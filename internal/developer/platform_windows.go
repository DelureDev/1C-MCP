package developer

import (
	"context"
	"debug/pe"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Discover accepts an explicit owner selection, or exactly one verified
// installation. Do not search the current directory or PATH.
func Discover(path string) (Platform, *fault) {
	if path != "" {
		return identify(path)
	}
	candidates := map[string]string{}
	add := func(p string) { candidates[strings.ToLower(p)] = p }
	if base, e := windows.KnownFolderPath(windows.FOLDERID_ProgramFilesX64, 0); e == nil {
		dirs, _ := filepath.Glob(filepath.Join(base, "1cv8", "8.3.27.*", "bin", "1cv8.exe"))
		for _, p := range dirs {
			add(p)
		}
	}
	// The connector may belong to a non-standard installation. Only read its
	// location. Registering or instantiating COM is not required by the server.
	k, e := registry.OpenKey(registry.CLASSES_ROOT, `CLSID\{181e893d-73a4-4722-b61d-d604b3d67d47}\InprocServer32`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if e == nil {
		dll, _, e := k.GetStringValue("")
		k.Close()
		if e == nil && strings.EqualFold(filepath.Base(dll), "comcntr.dll") {
			add(filepath.Join(filepath.Dir(dll), "1cv8.exe"))
		}
	}
	var found []Platform
	for _, candidate := range candidates {
		if p, f := identify(candidate); f == nil {
			found = append(found, p)
		}
	}
	return pickPlatform(found)
}

func identify(path string) (Platform, *fault) {
	return identifyBinary(path, "1cv8.exe")
}
func identifyBinary(path, name string) (Platform, *fault) {
	if !local(path) || !strings.EqualFold(filepath.Base(path), name) {
		return Platform{}, platformMissing
	}
	f, e := inputFile(path, true)
	if e != nil {
		return Platform{}, platformMissing
	}
	defer f.Close()
	image, e := pe.NewFile(f)
	if e != nil {
		return Platform{}, platformMissing
	}
	defer image.Close()
	if image.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		return Platform{}, platformMissing
	}
	version := binaryVersion(path, name)
	if !buildVersion.MatchString(version) || !signedExecutable(path) {
		return Platform{}, platformMissing
	}
	hash, e := transfer(context.Background(), f, nil)
	if e != nil {
		return Platform{}, platformMissing
	}
	return Platform{Exe: path, Version: version, SHA: hash}, nil
}

func fileVersion(path string) string { return binaryVersion(path, "1cv8.exe") }
func binaryVersion(path, name string) string {
	n, e := windows.GetFileVersionInfoSize(path, nil)
	if e != nil || n == 0 || n > 4<<20 {
		return ""
	}
	buf := make([]byte, n)
	base := unsafe.Pointer(&buf[0])
	if windows.GetFileVersionInfo(path, 0, n, base) != nil {
		return ""
	}
	defer runtime.KeepAlive(buf)
	var v *windows.VS_FIXEDFILEINFO
	var size uint32
	if windows.VerQueryValue(base, `\`, unsafe.Pointer(&v), &size) != nil || v == nil || uintptr(size) < unsafe.Sizeof(*v) || v.Signature != 0xfeef04bd {
		return ""
	}
	var lang *uint16
	if windows.VerQueryValue(base, `\VarFileInfo\Translation`, unsafe.Pointer(&lang), &size) != nil || lang == nil || size < 4 {
		return ""
	}
	pair := unsafe.Slice(lang, 2)
	key := fmt.Sprintf(`\StringFileInfo\%04x%04x\OriginalFilename`, pair[0], pair[1])
	var original *uint16
	if windows.VerQueryValue(base, key, unsafe.Pointer(&original), &size) != nil || original == nil || size == 0 || size > 256 ||
		!strings.EqualFold(windows.UTF16ToString(unsafe.Slice(original, size)), name) {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.%d", v.FileVersionMS>>16, v.FileVersionMS&65535, v.FileVersionLS>>16, v.FileVersionLS&65535)
}

func signedExecutable(path string) bool {
	name, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return false
	}
	info := windows.WinTrustFileInfo{Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: name}
	trust := windows.WinTrustData{
		Size:     uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice: windows.WTD_UI_NONE, UnionChoice: windows.WTD_CHOICE_FILE,
		StateAction: windows.WTD_STATEACTION_VERIFY, FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&info),
		ProvFlags: windows.WTD_CACHE_ONLY_URL_RETRIEVAL,
	}
	e = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &trust)
	trust.StateAction = windows.WTD_STATEACTION_CLOSE
	closeErr := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &trust)
	return e == nil && closeErr == nil
}

func childEnv(localDebug bool) []uint16 {
	var env []uint16
	for _, k := range strings.Fields("APPDATA COMMONPROGRAMFILES COMPUTERNAME HOMEDRIVE HOMEPATH LOCALAPPDATA NO_PROXY NUMBER_OF_PROCESSORS PROCESSOR_ARCHITECTURE PROGRAMDATA PROGRAMFILES SYSTEMDRIVE SYSTEMROOT TEMP TMP USERDOMAIN USERNAME USERPROFILE WINDIR") {
		// 1C may route the local DebuggerURL through the user's Internet
		// proxy. Only this test process gets an exception for its own broker.
		v := os.Getenv(k)
		if k == "NO_PROXY" {
			if !localDebug {
				continue
			}
			v = "127.0.0.1,localhost"
		}
		if v != "" {
			raw, err := windows.UTF16FromString(k + "=" + v)
			if err == nil {
				env = append(env, raw...)
			}
		}
	}
	return append(env, 0)
}

func localCommandLine(exe string, args []string) string {
	if !strings.EqualFold(filepath.Base(exe), "1cv8c.exe") || len(args) < 7 ||
		args[0] != "/F" || args[5] != "/DEBUGGERURL" || strings.ContainsAny(args[1]+args[6], "\"\r\n") {
		return windows.ComposeCommandLine(append([]string{exe}, args...))
	}
	// 1C parses /F"path" and a quoted HTTP URL itself. Both values are
	// calculated locally, never supplied by a debug client.
	return windows.ComposeCommandLine([]string{exe}) + ` /F"` + args[1] + `" ` +
		windows.ComposeCommandLine(args[2:6]) + ` "` + args[6] + `" ` + strings.Join(mapEscaped(args[7:]), " ")
}
func mapEscaped(args []string) []string {
	escaped := make([]string, len(args))
	for k, arg := range args {
		escaped[k] = windows.EscapeArg(arg)
	}
	return escaped
}

// Never pass through a shell. Start suspended to avoid a race in which the
// child creates another process before it is assigned to the kill-on-close job.
func runProcess(ctx context.Context, exe string, args []string, cwd string) (int, error) {
	return runLocalProcess(ctx, exe, args, cwd, false)
}
func runLocalProcess(ctx context.Context, exe string, args []string, cwd string, visible bool) (int, error) {
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	app, e := windows.UTF16PtrFromString(exe)
	if e != nil {
		return -1, e
	}
	dir, e := windows.UTF16PtrFromString(cwd)
	if e != nil {
		return -1, e
	}
	cmd, e := windows.UTF16PtrFromString(localCommandLine(exe, args))
	if e != nil {
		return -1, e
	}
	job, e := windows.CreateJobObject(nil, nil)
	if e != nil {
		return -1, e
	}
	defer windows.CloseHandle(job)
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, e = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); e != nil {
		return -1, e
	}
	start := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Flags: windows.STARTF_USESHOWWINDOW, ShowWindow: windows.SW_HIDE}
	if visible {
		start.ShowWindow = windows.SW_SHOWNORMAL
	}
	var child windows.ProcessInformation
	env := childEnv(strings.EqualFold(filepath.Base(exe), "1cv8c.exe") && len(args) > 6 && args[2] == "/DEBUG" && args[5] == "/DEBUGGERURL" && strings.HasPrefix(args[6], "http://127.0.0.1:"))
	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.CREATE_UNICODE_ENVIRONMENT)
	if e = windows.CreateProcess(app, cmd, nil, nil, false, flags, &env[0], dir, &start, &child); e != nil {
		return -1, e
	}
	defer windows.CloseHandle(child.Process)
	defer windows.CloseHandle(child.Thread)
	if e = windows.AssignProcessToJobObject(job, child.Process); e != nil {
		windows.TerminateProcess(child.Process, 1)
		windows.WaitForSingleObject(child.Process, 3000)
		return -1, e
	}
	if _, e = windows.ResumeThread(child.Thread); e != nil {
		return -1, e
	}
	for {
		status, err := windows.WaitForSingleObject(child.Process, 100)
		if err != nil {
			return -1, err
		}
		if ctx.Err() != nil {
			windows.TerminateJobObject(job, 1)
			windows.WaitForSingleObject(child.Process, 3000)
			return -1, ctx.Err()
		}
		if status == windows.WAIT_OBJECT_0 {
			var code uint32
			if e = windows.GetExitCodeProcess(child.Process, &code); e != nil {
				return -1, e
			}
			return int(code), nil
		}
		if status != uint32(windows.WAIT_TIMEOUT) {
			return -1, platformMissing
		}
	}
}
