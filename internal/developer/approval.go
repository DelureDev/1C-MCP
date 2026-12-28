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
	needConsent = &fault{Code: "LOCAL_APPROVAL_REQUIRED", Message: "Требуется локальное разрешение владельца на конкретное задание и SHA-256 через dev-approve. После разрешения создайте новый request_id."}
	consentUsed = &fault{Code: "APPROVAL_USED", Message: "Разрешение уже израсходовано. Проверьте прежнее задание, не повторяйте применение."}
)

// Resolve only a completed verified build in this profile. Model input never
// names a host path. Even an old receipt cannot replace checking the bytes.
func (e *Engine) built(ctx context.Context, id, sha string, h head) (record, *fault) {
	if !e.c.AllowBuild || !idWithPrefix(id, "artifact_") || !digestKey.MatchString(sha) {
		return record{}, invalid
	}
	b, f := e.read(strings.TrimPrefix(id, "artifact_"))
	if f != nil || b.Operation != "dev_build" || b.State != "completed" || b.Verdict != "passed" || b.Effect != "built" || b.Artifact != id || b.ArtifactSHA != sha ||
		!packageType(b.Kind) || !digestKey.MatchString(b.SourceSHA) || !digestKey.MatchString(b.ExportSHA) {
		return record{}, stale
	}
	if h.Request != "" && (b.Workspace != h.Workspace || b.Revision != h.Revision) {
		return record{}, stale
	}
	if b.Kind == "cfe" && h.Request != "" {
		g, update := e.c.extensionUpdate(b.Name)
		if update != (b.ExtensionBaseline != "") || update && (g.SourceSHA != b.ExtensionBaseline || g.UUID != b.ExtensionUUID) {
			return record{}, extensionIdentity
		}
	}
	digest, err := fileDigest(ctx, artifactFile(e.workDir(b.Request), b.Kind))
	if err != nil || digest != sha {
		return record{}, stale
	}
	return b, nil
}

func ExportArtifact(ctx context.Context, path, id, sha, dest string) *fault {
	e, f := newEngine(path, runProcess)
	if f != nil {
		return f
	}
	defer e.Close()
	b, f := e.built(ctx, id, sha, head{})
	if f != nil {
		return f
	}
	if !local(dest) || !strings.EqualFold(filepath.Ext(dest), "."+b.Kind) || strings.HasPrefix(strings.ToLower(dest), strings.ToLower(e.c.Root+string(os.PathSeparator))) {
		return denied
	}
	if _, err := copyImage(ctx, artifactFile(e.workDir(b.Request), b.Kind), dest, sha); err != nil {
		return denied
	}
	return nil
}

type approval struct {
	Digest  string `json:"digest"`
	Expires int64  `json:"expires"`
}

func (e *Engine) approvalFile(b record, suite string) string {
	return filepath.Join(e.workDir(b.Request), "approval-"+suite+".json")
}
func (e *Engine) ownerConsent(b record, suite string) string {
	// Static suite hashes are part of the original profile. Bind a later
	// grant separately so reusing its ID never transfers old consent.
	for _, g := range e.c.owner.Suites {
		if g.ID == suite {
			return hashJSON([]any{consentDigest(b, suite), g})
		}
	}
	return consentDigest(b, suite)
}
func consentDigest(b record, suite string) string {
	return hashJSON([]any{b.Profile, b.RequestDigest, b.Status, suite})
}

// Approve is a local CLI operation only. No MCP handler accepts the path,
// writes an authorization, registers an executable or changes permissions.
func Approve(ctx context.Context, path, job, sha, suite string) *fault {
	if !idWithPrefix(job, "job_") || !digestKey.MatchString(sha) || suite != "" && !targetKey.MatchString(suite) {
		return invalid
	}
	e, f := newEngine(path, runProcess)
	if f != nil {
		return f
	}
	defer e.Close()
	lock, err := e.acquireWriter("")
	if err != nil {
		return busy
	}
	defer lock.Close()
	if f = e.recoverPending(); f != nil {
		return f
	}
	b, f := e.read(strings.TrimPrefix(job, "job_"))
	if f != nil || b.State != "completed" || b.Verdict != "passed" {
		return denied
	}
	h, _, f := e.snapshot(Input{Workspace: b.Workspace, Revision: b.Revision})
	if f != nil {
		return f
	}
	if f = e.ensureImage(ctx, h); f != nil {
		return f
	}
	expires := time.Now().Add(previewTTL).Unix()
	switch b.Operation {
	case "dev_build":
		s, ok := e.suite(suite)
		if !ok || s.Kind != b.Kind || (s.Kind != "epf" && s.Kind != "erf") || h.Staged {
			return denied
		}
		if _, f = e.built(ctx, b.Artifact, sha, h); f != nil {
			return f
		}
	case "dev_prepare_apply":
		if suite != "" || b.ApprovalSHA != sha || b.Expires <= time.Now().Unix() {
			return stale
		}
		expires = b.Expires
	default:
		return denied
	}
	name := e.approvalFile(b, suite)
	if !e.current() || ctx.Err() != nil {
		return denied
	}
	if _, err := os.Lstat(name + ".used"); !os.IsNotExist(err) {
		return consentUsed
	}
	next := approval{Digest: e.ownerConsent(b, suite), Expires: expires}
	// A build may outlive its unused grant. Only an explicit local approval
	// under the writer lock can renew that identical build and suite.
	if _, err := os.Lstat(name); !os.IsNotExist(err) {
		raw, err := readSmall(name, 1024)
		var old approval
		if b.Operation != "dev_build" || err != nil || json.Unmarshal(raw, &old) != nil ||
			old.Digest != next.Digest || old.Expires <= 0 || old.Expires > time.Now().Unix() ||
			writeRecord(name, next) != nil {
			return denied
		}
		return nil
	}
	value, err := json.Marshal(next)
	if err != nil || writeNew(name, value) != nil {
		return denied
	}
	return nil
}

func (e *Engine) consent(b record, suite string, consume bool) *fault {
	if !requestID.MatchString(b.Request) || suite != "" && !targetKey.MatchString(suite) {
		return denied
	}
	p := e.approvalFile(b, suite)
	if _, err := os.Lstat(p + ".used"); !os.IsNotExist(err) {
		return consentUsed
	}
	var a approval
	data, err := readSmall(p, 1024)
	if err != nil || json.Unmarshal(data, &a) != nil || a.Digest != e.ownerConsent(b, suite) || a.Expires <= time.Now().Unix() {
		return needConsent
	}
	if consume && writeNew(p+".used", data) != nil {
		return consentUsed
	}
	return nil
}
