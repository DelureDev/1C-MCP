package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// This journal belongs to the protected profile. The checksum detects torn,
// corrupt or accidentally edited records. The ownership boundary is the OS
// user, not an attacker controlling that same account.
type record struct {
	Status
	Profile           string
	RequestDigest     string
	Issues            []Issue
	Changes           []Change
	Edits             []Edit
	Candidate         string
	Preview           string
	Saved             *head              `json:",omitempty"`
	Measurements      []Measurement      `json:",omitempty"`
	Commands          []InheritedCommand `json:",omitempty"`
	Manifest          []FileInfo         `json:",omitempty"`
	ExtensionBaseline string             `json:",omitempty"`
	SuiteSHA          string             `json:",omitempty"`
	CommitProof       string             `json:",omitempty"`
	Checksum          string
}

func changesHead(op string) bool {
	return op == "dev_refresh" || op == "dev_stage" || op == "dev_restore" || op == "dev_apply"
}
func (e *Engine) jobPath(id string) string { return filepath.Join(e.c.Root, "jobs", id+".json") }
func (e *Engine) save(j record) error {
	if !requestID.MatchString(j.Request) {
		return denied
	}
	j.IssueCount = len(j.Issues)
	if j.IssueCount != 0 && !slices.Contains(j.Results, "issues") {
		j.Results = append(slices.Clone(j.Results), "issues")
	}
	j.Checksum = ""
	j.Checksum = hashJSON(j)
	return writeRecord(e.jobPath(j.Request), j)
}
func (e *Engine) read(id string) (record, *fault) {
	if !requestID.MatchString(id) {
		return record{}, denied
	}
	b, err := readSmall(e.jobPath(id), 16<<20)
	if err != nil {
		return record{}, denied
	}
	var j record
	if json.Unmarshal(b, &j) != nil || j.Profile != e.c.fingerprint || j.Request != id || j.Job != "job_"+id {
		return record{}, denied
	}
	s := j.Checksum
	j.Checksum = ""
	if s == "" || s != hashJSON(j) {
		return record{}, incomplete
	}
	return j, nil
}

func (e *Engine) finishingPath(id string) string {
	return filepath.Join(e.c.Root, ".finishing-"+id)
}

// A worker first makes the outcome durable, then updates last-job and
// reconciles pending.json while it still owns the profile. A caller must
// not start the next operation on the strength of the first write alone.
// Only mask the current request while a writer is present. If the owner
// died after the durable write, keep the receipt visible for recovery.
func (e *Engine) visibleReceipt(j record) record {
	if j.State == "running" {
		return j
	}
	raw, err := readSmall(filepath.Join(e.c.Root, "pending.json"), 256)
	var pending string
	if err == nil && json.Unmarshal(raw, &pending) == nil {
		if pending != j.Request {
			return j
		}
	} else if _, err := os.Lstat(e.finishingPath(j.Request)); os.IsNotExist(err) {
		return j
	}
	if lock, err := tryLock(e.c.Root); err == nil {
		defer lock.Close()
		// If another process already released the lock, a leftover marker
		// is harmless. Only remove the file bound to this exact request.
		e.removeFinishing(j.Request)
		return j
	}
	j.Status = Status{
		Job: j.Job, Request: j.Request, Operation: j.Operation, State: "running",
		Phase: "finalizing", Verdict: "not_run", Bindings: "not_run", Effect: "unknown",
	}
	return j
}

func (e *Engine) status(id string) (record, *fault) {
	j, f := e.read(id)
	if f != nil {
		return record{}, f
	}
	if j.State != "running" {
		return e.visibleReceipt(j), nil
	}
	lock, err := tryLock(e.c.Root)
	if err != nil {
		return j, nil
	}
	defer lock.Close()
	if f = e.recoverPending(); f != nil {
		return record{}, f
	}
	return e.readIdle(id)
}

// Only under the writer lock, after reconciling pending.json. If the
// process stopped between reservation and publishing the pending marker,
// no worker could have started. Keep the original key consumed.
func (e *Engine) readIdle(id string) (record, *fault) {
	j, f := e.read(id)
	if f != nil || j.State != "running" {
		return j, f
	}
	if j.Phase != "accepted" || j.Effect != "none" || len(j.Steps) != 0 {
		return record{}, incomplete
	}
	j.State = "failed"
	j.Phase = "interrupted"
	j.Error = incomplete
	j.Verdict = "blocked"
	if e.save(j) != nil {
		return record{}, incomplete
	}
	return j, nil
}

// A running job without a writer is never restarted. Only the lock holder
// reconciles it. A stage may have reached Designer or published its head.
func (e *Engine) recoverPending() *fault {
	return e.finishPending("")
}

// While publishing, move the marker to a request-specific name before
// releasing the writer. Recovery already owns the lock of a stopped writer
// and can remove its pending marker directly.
func (e *Engine) finishPending(finishing string) *fault {
	name := filepath.Join(e.c.Root, "pending.json")
	if _, err := os.Lstat(name); os.IsNotExist(err) {
		if finishing != "" {
			return incomplete
		}
		return nil
	}
	b, err := readSmall(name, 256)
	var id string
	if err != nil || json.Unmarshal(b, &id) != nil || !requestID.MatchString(id) {
		return incomplete
	}
	if finishing != "" && finishing != id {
		return incomplete
	}
	j, f := e.read(id)
	if f != nil {
		return incomplete
	}
	if j.State == "running" {
		j.State = "unknown"
		j.Phase = "interrupted"
		j.Verdict = "blocked"
		j.Error = interrupted
		if changesHead(j.Operation) {
			j.Effect = "unknown"
		}
		if e.save(j) != nil {
			return incomplete
		}
	}
	if (changesHead(j.Operation) || e.c.Personal) && j.State == "unknown" {
		if writeRecord(filepath.Join(e.c.Root, "quarantine.json"), id) != nil {
			return incomplete
		}
	}
	if finishing != "" {
		if renameImage(name, e.finishingPath(id)) != nil {
			return incomplete
		}
	} else if os.Remove(name) != nil {
		return incomplete
	}
	return nil
}

func (e *Engine) removeFinishing(id string) {
	if !requestID.MatchString(id) {
		return
	}
	path := e.finishingPath(id)
	data, err := readSmall(path, 256)
	var marker string
	if err == nil && json.Unmarshal(data, &marker) == nil && marker == id {
		_ = os.Remove(path)
	}
}

func (e *Engine) replay(id, digest string, idle bool) (Status, *fault) {
	read := e.read
	if idle {
		read = e.readIdle
	}
	j, f := read(id)
	if f != nil {
		return Status{}, f
	}
	if j.RequestDigest != digest {
		return Status{}, conflict
	}
	if !idle {
		j = e.visibleReceipt(j)
	}
	return j.Status, nil
}

// A terminal receipt is visible just before the writer closes its handle.
// Allow that short handoff, even across processes. Do not queue behind a
// running Designer job, and never retry an operation once it was admitted.
func (e *Engine) acquireWriter(id string) (*os.File, error) {
	var lock *os.File
	var err error
	for _, delay := range []time.Duration{0, 5, 10, 20, 40} {
		if delay > 0 {
			time.Sleep(delay * time.Millisecond)
		}
		lock, err = tryLock(e.c.Root)
		if err == nil {
			return lock, nil
		}
		if _, exists := os.Lstat(e.jobPath(id)); exists == nil {
			break
		}
		raw, readErr := readSmall(filepath.Join(e.c.Root, "pending.json"), 256)
		var current string
		if readErr == nil && json.Unmarshal(raw, &current) == nil {
			if job, f := e.read(current); f == nil && job.State == "running" {
				break
			}
		}
	}
	return nil, err
}

func (e *Engine) submit(op string, in Input) (Status, *fault) {
	digest := hashJSON([]any{e.c.fingerprint, op, in})
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil {
		return Status{}, denied
	}
	lock, err := e.acquireWriter(in.Request)
	if err != nil {
		if _, err = os.Lstat(e.jobPath(in.Request)); err == nil {
			return e.replay(in.Request, digest, false)
		}
		return Status{}, busy
	}
	started := false
	defer func() {
		if !started {
			lock.Close()
		}
	}()
	if f := e.recoverPending(); f != nil {
		return Status{}, f
	}
	if _, err = os.Lstat(e.jobPath(in.Request)); !os.IsNotExist(err) {
		return e.replay(in.Request, digest, true)
	}
	if e.c.Personal {
		if _, err = os.Lstat(e.loanPath()); !os.IsNotExist(err) {
			return Status{}, needRecovery
		}
	}
	if e.c.Personal || changesHead(op) || op == "dev_prepare_apply" {
		if _, err = os.Lstat(filepath.Join(e.c.Root, "quarantine.json")); !os.IsNotExist(err) {
			return Status{}, interrupted
		}
	}
	jobs, err := publishedFiles(filepath.Join(e.c.Root, "jobs"))
	// Leave enough journal entries for the safety backup, preparation
	// and restoration of every retained workspace after an update.
	limit := e.jobLimit()
	if e.c.AllowRestore && op != "dev_backup" && op != "dev_restore" && !(op == "dev_prepare_apply" && in.Kind == "restore") {
		limit -= 3 * maxCopies
	}
	if err != nil || len(jobs) >= limit {
		return Status{}, quota
	}
	if !e.current() {
		return Status{}, denied
	}
	j := record{Status: Status{Request: in.Request, Job: "job_" + in.Request, Operation: op, State: "running", Phase: "accepted", Verdict: "not_run", Bindings: "not_run", Effect: "none", Workspace: in.Workspace, Revision: in.Revision},
		Profile: e.c.fingerprint, RequestDigest: digest}
	if e.save(j) != nil || writeRecord(filepath.Join(e.c.Root, "pending.json"), in.Request) != nil {
		return Status{}, incomplete
	}
	started = true
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		// The pending marker belongs to the profile. After unlocking,
		// only our own finalizing marker may be removed.
		var finishing bool
		defer func() {
			lock.Close()
			if finishing {
				e.removeFinishing(j.Request)
			}
		}()
		finishing = e.work(j, in)
	}()
	return j.Status, nil
}

func (e *Engine) work(j record, in Input) bool {
	// The worker outlives the incoming RPC. Server shutdown interrupts the
	// native job, but the result is still recorded under the original ID.
	ctx, cancel := context.WithTimeout(e.ctx, time.Duration(e.c.TimeoutSeconds)*time.Second*3)
	defer cancel()
	f := e.execute(ctx, &j, in)
	f = e.finishPersonal(&j, f)
	if f != nil {
		j.State = "failed"
		j.Error = f
		j.Verdict = "blocked"
		if j.Effect == "unknown" || f == interrupted {
			j.State = "unknown"
		}
	} else {
		j.State = "completed"
		j.Phase = "done"
		if j.Verdict == "not_run" {
			j.Verdict = "passed"
		}
	}
	if e.c.Personal && j.State == "completed" && j.Verdict == "passed" && slices.Contains([]string{"dev_backup", "dev_stage", "dev_extension_snapshot"}, j.Operation) {
		tidy, stop := context.WithTimeout(context.Background(), time.Minute)
		size, err := e.tidyJob(tidy, j)
		j.Reclaimed, j.CleanupPending = size, err != nil
		stop()
	}
	if e.save(j) == nil {
		if e.c.Personal {
			_ = writeRecord(filepath.Join(e.c.Root, "last-job.json"), j.Request)
		}
		return e.finishPending(j.Request) == nil
	}
	return false
}

func (e *Engine) advance(j *record, phase string) *fault {
	if !e.current() {
		return denied
	}
	j.Phase = phase
	if e.save(*j) != nil {
		return incomplete
	}
	return nil
}
