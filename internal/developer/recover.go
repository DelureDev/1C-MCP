package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
)

// Recover is an owner-only reconciliation of one interrupted operation. The
// CLI has no input path for a 1CD and never replays a native command. Require
// the digest observed by the owner after the original writer stopped.
func Recover(ctx context.Context, path, id, digest string) *fault {
	if !requestID.MatchString(id) || !digestKey.MatchString(digest) {
		return invalid
	}
	e, f := newEngine(path, runProcess)
	if f != nil {
		return f
	}
	defer e.Close()
	if !e.c.Personal {
		return denied
	}
	// A final receipt can be visible just before the writer releases its
	// lock. Use the same bounded handoff as local approval and tidy. A
	// running operation still returns busy, and no work is replayed.
	lock, err := e.acquireWriter("")
	if err != nil {
		return busy
	}
	defer lock.Close()
	if f = e.recoverPending(); f != nil {
		return f
	}
	j, f := e.read(id)
	if f != nil {
		return f
	}
	quarantine := filepath.Join(e.c.Root, "quarantine.json")
	raw, qerr := readSmall(quarantine, 256)
	var request string
	if qerr == nil {
		if json.Unmarshal(raw, &request) != nil || request != id {
			return denied
		}
	} else if !os.IsNotExist(qerr) {
		return denied
	}
	where := image(e.c.Root)
	var l loan
	if _, err = os.Lstat(e.loanPath()); !os.IsNotExist(err) {
		l, f = e.readLoan()
		if f != nil || l.Request != id {
			return denied
		}
		where, f = e.whereabouts(l)
		if f != nil {
			return f
		}
	}
	if request == "" && l.Request == "" {
		return denied
	}
	hash, err := fileDigest(ctx, where)
	if err != nil {
		return baseBusy
	}
	if hash != digest || !e.current() {
		return stale
	}
	if j.State != "unknown" {
		// The receipt made it to disk just before quarantine removal.
		if l.Request != "" || j.Phase != "reconciled" || j.State != "failed" && j.State != "completed" {
			return denied
		}
		if os.Remove(quarantine) != nil {
			return incomplete
		}
		return nil
	}
	if request == "" && writeRecord(quarantine, id) != nil {
		return incomplete
	}
	if _, err = os.Lstat(e.debugPath()); !os.IsNotExist(err) {
		var t debugTicket
		data, err := readSmall(e.debugPath(), 64<<10)
		if err != nil || j.Operation != "dev_debug_host" || json.Unmarshal(data, &t) != nil || t.Request != id || t.Profile != e.c.fingerprint || os.Remove(e.debugPath()) != nil {
			return needRecovery
		}
	}
	h, f := e.personalHead()
	if f != nil {
		return f
	}
	published := h.Request == id
	if published && (j.CommitProof == "" || j.CommitProof != hashJSON(h) || hash != h.Image) {
		return needRecovery
	}
	if l.Request != "" && !l.Claimed {
		// A manual change raced the initial move. No child was allowed to run.
		// Preserve the actual file verbatim and force an explicit refresh.
		if published {
			return needRecovery
		}
		if where != image(e.c.Root) {
			if f = e.relocate(ctx, l, where, image(e.c.Root), digest); f != nil {
				return f
			}
		}
		if os.Remove(e.loanPath()) != nil {
			return incomplete
		}
	} else if l.Request != "" {
		if f = e.settle(ctx, &j, true); f != nil {
			return f
		}
	}
	j.State, j.Phase, j.Verdict, j.Error, j.Effect = "failed", "reconciled", "blocked", interrupted, "not_published"
	if l.Request != "" && l.Claimed {
		j.Effect = "rolled_back"
	}
	if published {
		if j.SupportSHA != h.SupportSHA || j.Bindings != "passed" && j.Bindings != "failed" {
			return needRecovery
		}
		effect := map[string]string{"dev_stage": "staged", "dev_apply": "applied", "dev_restore": "restored", "dev_refresh": "refreshed", "dev_snapshot": "snapshot"}[j.Operation]
		if effect == "" {
			return needRecovery
		}
		j.State, j.Verdict, j.Error, j.Effect = "completed", "passed", nil, effect
		j.Workspace, j.Parent, j.Revision = h.Workspace, h.Parent, h.Revision
	}
	if j.Operation == "dev_backup" {
		bid := "backup_" + id
		if _, err = os.Lstat(e.pointPath(bid)); !os.IsNotExist(err) {
			// A synced intent contains the complete trial, hash and saved head.
			// A manifest without matching evidence cannot authorize a restore.
			p, bad := e.readPoint(bid)
			if bad != nil || j.CommitProof != hashJSON(p) || j.Backup != bid || j.Saved == nil || *j.Saved != h ||
				j.BackupSHA != h.Image || j.ExportSHA != h.Tree || j.Revision != h.Revision || j.Workspace != h.Workspace ||
				len(j.Steps) != 1 || j.Steps[0].Kind != "export" || j.Steps[0].Status != "passed" || j.SupportSHA != h.SupportSHA {
				return corruptPoint
			}
			if f = e.verifyPoint(ctx, p, h.Image); f != nil {
				return f
			}
			j.State, j.Verdict, j.Error, j.Effect = "completed", "passed", nil, "backup_verified"
		}
	}
	if !e.current() || e.save(j) != nil || os.Remove(quarantine) != nil {
		return incomplete
	}
	_, f = e.pruneBlocks()
	return f
}
