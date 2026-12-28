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

func (e *Engine) status(id string) (record, *fault) {
	j, f := e.read(id)
	if f != nil || j.State != "running" {
		return j, f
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
	name := filepath.Join(e.c.Root, "pending.json")
	if _, err := os.Lstat(name); os.IsNotExist(err) {
		return nil
	}
	b, err := readSmall(name, 256)
	var id string
	if err != nil || json.Unmarshal(b, &id) != nil || !requestID.MatchString(id) {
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
	if os.Remove(name) != nil {
		return incomplete
	}
	return nil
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
		defer lock.Close()
		e.work(j, in)
	}()
	return j.Status, nil
}

func (e *Engine) work(j record, in Input) {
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
		_ = e.recoverPending()
	}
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
