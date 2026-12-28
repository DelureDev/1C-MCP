package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	externalChange = &fault{Code: "EXTERNAL_CHANGE", Message: "Файл личной базы изменён вне MCP. Закройте свои сеансы, сверьте dev_workspace и явно перечитайте состояние через dev_refresh. Прежний план нельзя применить."}
	needRecovery   = &fault{Code: "RECOVERY_REQUIRED", Message: "Осталась незавершённая операция с личной базой. Проверьте dev_workspace и исходный dev_status. Восстановление доступно владельцу через dev-recover."}
)

const personalJobs = 4096

func (e *Engine) jobLimit() int {
	if e.c.Personal {
		return personalJobs
	}
	return maxJobs
}

type loan struct {
	Claimed  bool `json:",omitempty"`
	Profile  string
	Request  string
	Image    string
	Checksum string
}

func (e *Engine) loanPath() string { return filepath.Join(e.c.Root, "checkout.json") }
func (e *Engine) readLoan() (loan, *fault) {
	var l loan
	raw, err := readSmall(e.loanPath(), 1024)
	if err != nil || json.Unmarshal(raw, &l) != nil || l.Profile != e.c.fingerprint || !requestID.MatchString(l.Request) || !digestKey.MatchString(l.Image) {
		return loan{}, needRecovery
	}
	check := l.Checksum
	l.Checksum = ""
	if check == "" || check != hashJSON(l) {
		return loan{}, needRecovery
	}
	l.Checksum = check
	return l, nil
}
func (e *Engine) loanTarget(l loan, path string) bool {
	root := e.workDir(l.Request)
	return path == image(root) || path == image(filepath.Join(root, "verify"))
}
func (e *Engine) whereabouts(l loan) (string, *fault) {
	root := e.workDir(l.Request)
	var where string
	for _, p := range []string{image(e.c.Root), image(root), image(filepath.Join(root, "verify"))} {
		_, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || where != "" || !validDir(filepath.Dir(p)) {
			return "", needRecovery
		}
		where = p
	}
	if where == "" {
		return "", needRecovery
	}
	return where, nil
}

// Only move a regular, uniquely linked file within an owner-only profile.
// Never use a copy fallback, overwrite a destination or borrow a live file.
func (e *Engine) relocate(ctx context.Context, l loan, from, to, want string) *fault {
	if !e.current() || !e.c.Personal || !digestKey.MatchString(want) || !validDir(filepath.Dir(from)) || !validDir(filepath.Dir(to)) ||
		(!e.loanTarget(l, from) && from != image(e.c.Root)) || (!e.loanTarget(l, to) && to != image(e.c.Root)) || from == to {
		return denied
	}
	if _, err := os.Lstat(to); !os.IsNotExist(err) {
		return needRecovery
	}
	file, err := editImageFile(from)
	if err != nil {
		return baseBusy
	}
	info, err := file.Stat()
	file.Close()
	if err != nil || ctx.Err() != nil {
		return incomplete
	}
	if renameImage(from, to) != nil {
		return baseBusy
	}
	current, err := os.Lstat(to)
	if err != nil || !os.SameFile(info, current) {
		return needRecovery
	}
	actual, err := fileDigest(ctx, to)
	if err != nil || actual != want {
		return needRecovery
	}
	return nil
}

func (e *Engine) checkout(ctx context.Context, j *record, h head, root string) (*driver, *fault) {
	if _, err := os.Lstat(e.loanPath()); !os.IsNotExist(err) {
		return nil, needRecovery
	}
	source := image(e.c.Root)
	actual, err := fileDigest(ctx, source)
	if err != nil {
		return nil, baseBusy
	}
	if h.Image != "" && actual != h.Image {
		return nil, externalChange
	}
	if f := e.advance(j, "checkpoint"); f != nil {
		return nil, f
	}
	p, f := e.capture(ctx, source, actual)
	if f != nil {
		return nil, f
	}
	l := loan{Profile: e.c.fingerprint, Request: j.Request, Image: p.Image}
	l.Checksum = hashJSON(l)
	if !e.current() || writeRecord(e.loanPath(), l) != nil {
		return nil, incomplete
	}
	if f = e.relocate(ctx, l, source, image(root), actual); f != nil {
		// If the original is still at home, no native operation has started.
		if where, bad := e.whereabouts(l); bad == nil && where == source {
			_ = os.Remove(e.loanPath())
		}
		return nil, f
	}
	l.Claimed = true
	l.Checksum = ""
	l.Checksum = hashJSON(l)
	if writeRecord(e.loanPath(), l) != nil {
		return nil, needRecovery
	}
	j.Effect = "scratch_only"
	if j.Operation == "dev_restore" {
		saved, f := e.readPoint(j.Restore)
		if f != nil {
			return nil, f
		}
		if f = e.rewind(ctx, image(root), saved, j.RestoreSHA); f != nil {
			return nil, f
		}
	}
	return &driver{c: e.c, root: root, run: e.run}, nil
}

// There is only one head per personal profile. Validate the referenced source
// tree and checksum before returning it, even when resuming an old process.
func (e *Engine) personalHead() (head, *fault) {
	entries, err := publishedFiles(filepath.Join(e.c.Root, "heads"))
	if err != nil || len(entries) > 1 {
		return head{}, incomplete
	}
	if len(entries) == 0 {
		return head{}, nil
	}
	id, ok := strings.CutSuffix(entries[0].Name(), ".json")
	if !ok || !idWithPrefix(id, "ws_") {
		return head{}, incomplete
	}
	var h head
	raw, err := readSmall(e.headFile(id), 4096)
	if err != nil || json.Unmarshal(raw, &h) != nil || !digestKey.MatchString(h.Image) {
		return head{}, incomplete
	}
	h, _, f := e.snapshot(Input{Workspace: id, Revision: h.Revision})
	return h, f
}

func (e *Engine) ensureImage(ctx context.Context, h head) *fault {
	if !e.c.Personal {
		return nil
	}
	if _, err := os.Lstat(e.loanPath()); !os.IsNotExist(err) {
		return needRecovery
	}
	digest, err := fileDigest(ctx, image(e.c.Root))
	if err != nil {
		return baseBusy
	}
	if digest != h.Image {
		return externalChange
	}
	return nil
}

// Complete a checkout using the published head as the commit record. A
// partially loaded package, failed stage or scratch test is never published.
func (e *Engine) settle(ctx context.Context, j *record, manual bool) *fault {
	if _, err := os.Lstat(e.loanPath()); os.IsNotExist(err) {
		return nil
	}
	l, f := e.readLoan()
	if f != nil || l.Request != j.Request {
		return needRecovery
	}
	where, f := e.whereabouts(l)
	if f != nil {
		return f
	}
	if !l.Claimed || j.Effect == "none" && !manual {
		return needRecovery
	}
	h, f := e.personalHead()
	if f != nil {
		return f
	}
	want := l.Image
	published := h.Request == j.Request
	if published {
		want = h.Image
	}
	if where == image(e.c.Root) || published {
		got, err := fileDigest(ctx, where)
		if err != nil || got != want {
			return needRecovery
		}
	} else {
		p, f := e.readPoint("rolling")
		if f != nil || p.Image != want {
			return corruptPoint
		}
		if f = e.rewind(ctx, where, p, want); f != nil {
			return f
		}
	}
	if where != image(e.c.Root) {
		if f = e.relocate(ctx, l, where, image(e.c.Root), want); f != nil {
			return f
		}
	}
	if os.Remove(e.loanPath()) != nil {
		return needRecovery
	}
	if !published && j.Effect == "unknown" {
		j.Effect = "rolled_back"
	}
	return nil
}

func (e *Engine) finishPersonal(j *record, err *fault) *fault {
	if !e.c.Personal {
		return err
	}
	// A disconnected MCP client must not strand the only working file. Use a
	// bounded, independent cleanup context after the child process has exited.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if f := e.settle(ctx, j, false); f != nil {
		j.Effect = "unknown"
		return f
	}
	return err
}

func (e *Engine) workspaceStatus(ctx context.Context) (any, *fault) {
	lock, err := e.acquireWriter("")
	if err != nil {
		return nil, busy
	}
	defer lock.Close()
	if f := e.recoverPending(); f != nil {
		return nil, f
	}
	out := map[string]any{"mode": "personal", "state": "new", "target_id": e.c.Target}
	if _, err = os.Lstat(e.loanPath()); !os.IsNotExist(err) {
		l, f := e.readLoan()
		if f != nil {
			return nil, f
		}
		out["state"] = "recovery_required"
		out["request_id"] = l.Request
		out["checkpoint_sha256"] = l.Image
		where, f := e.whereabouts(l)
		if f != nil {
			return nil, f
		}
		got, err := fileDigest(ctx, where)
		if err != nil {
			return nil, baseBusy
		}
		out["image_sha256"] = got
		out["checkout_confirmed"] = l.Claimed
		return out, nil
	}
	if _, err = os.Lstat(filepath.Join(e.c.Root, "quarantine.json")); !os.IsNotExist(err) {
		raw, err := readSmall(filepath.Join(e.c.Root, "quarantine.json"), 256)
		var id string
		if err != nil || json.Unmarshal(raw, &id) != nil || !requestID.MatchString(id) {
			return nil, incomplete
		}
		out["state"] = "recovery_required"
		out["request_id"] = id
		got, err := fileDigest(ctx, image(e.c.Root))
		if err != nil {
			return nil, baseBusy
		}
		out["image_sha256"] = got
		return out, nil
	}
	h, f := e.personalHead()
	if f != nil {
		return nil, f
	}
	actual, err := fileDigest(ctx, image(e.c.Root))
	if err != nil {
		return nil, baseBusy
	}
	out["image_sha256"] = actual
	if h.Request != "" {
		out["workspace_id"], out["revision"], out["staged"] = h.Workspace, h.Revision, h.Staged
		out["state"] = "ready"
		if h.Image != actual {
			out["state"] = "external_change"
		}
		if h.Staged {
			out["baseline_revision"] = h.Baseline
		}
	}
	size, count, f := e.blockUsage()
	if f != nil {
		return nil, f
	}
	out["stored_bytes"], out["blocks"], out["checkpoint_limit_bytes"] = size, count, maxBlockStore
	entries, err := publishedFiles(filepath.Join(e.c.Root, "points"))
	if err != nil {
		return nil, incomplete
	}
	var points []map[string]string
	for _, entry := range entries {
		if entry.Name() == "rolling.json" {
			continue
		}
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !idWithPrefix(id, "backup_") {
			return nil, corruptPoint
		}
		b, f := e.read(strings.TrimPrefix(id, "backup_"))
		p, bad := e.readPoint(id)
		if f != nil || bad != nil || b.State != "completed" || b.Effect != "backup_verified" || b.Backup != id || b.BackupSHA != p.Image {
			return nil, corruptPoint
		}
		points = append(points, map[string]string{"backup_id": id, "revision": b.Revision, "image_sha256": p.Image})
	}
	if b, err := readSmall(filepath.Join(e.c.Root, "last-job.json"), 256); err == nil {
		var id string
		if json.Unmarshal(b, &id) == nil && requestID.MatchString(id) {
			if job, bad := e.read(id); bad == nil && job.State != "running" {
				out["last_job"] = map[string]string{"job_id": job.Job, "operation": job.Operation, "state": job.State, "verdict": job.Verdict, "effect": job.Effect}
			}
		}
	}
	out["checkpoints"] = points
	out["checkpoint_count"] = len(points)
	return out, nil
}

func (e *Engine) resume(ctx context.Context, j *record) (bool, *fault) {
	h, f := e.personalHead()
	if f != nil || h.Request == "" {
		return false, f
	}
	if f = e.ensureImage(ctx, h); f != nil {
		return false, f
	}
	old, f := e.read(h.Request)
	if f != nil {
		return false, f
	}
	j.Workspace, j.Parent, j.Revision, j.SupportSHA, j.Bindings = h.Workspace, h.Parent, h.Revision, h.SupportSHA, old.Bindings
	j.Effect = "resumed"
	return true, nil
}

func (e *Engine) refresh(ctx context.Context, j *record, h head, sha string) *fault {
	if !e.c.Personal || h.Image == sha || !digestKey.MatchString(sha) {
		return stale
	}
	// Confirm exactly the external bytes just reported to the owner. Never
	// promote a previous build, approval or extension after an outside edit.
	check := h
	check.Image = sha
	d, f := e.clone(ctx, j, check)
	if f != nil {
		return f
	}
	if f = e.publish(ctx, j, d, h, nil); f != nil {
		return f
	}
	j.Effect = "refreshed"
	return nil
}

func (e *Engine) checkedImage(h head) string {
	if e.c.Personal {
		return image(e.c.Root)
	}
	return image(e.workDir(h.Request))
}
func (e *Engine) pointForRevision(ctx context.Context, h head) (record, *fault) {
	entries, err := publishedFiles(filepath.Join(e.c.Root, "points"))
	if err != nil {
		return record{}, incomplete
	}
	for _, entry := range entries {
		if entry.Name() == "rolling.json" {
			continue
		}
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !idWithPrefix(id, "backup_") {
			return record{}, corruptPoint
		}
		b, f := e.read(strings.TrimPrefix(id, "backup_"))
		if f != nil || b.State != "completed" || b.Effect != "backup_verified" || b.Backup != id {
			return record{}, corruptPoint
		}
		if b.Revision == h.Revision {
			return e.verifiedBackup(ctx, id, h.Workspace, h.Revision)
		}
	}
	return record{}, nil
}
