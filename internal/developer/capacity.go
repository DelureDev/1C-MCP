package developer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Run under the profile writer lock. Each current applied revision needs
// two retained slots until its safety backup exists, then one to restore.
// Unrelated workspaces cannot spend that reserve. Temporary check images
// and trial restorations require extra disk space but are not retained.
func (e *Engine) capacity(op string, h head) *fault {
	if e.c.Personal {
		return nil
	} // One checked-out file, byte budget enforced before checkout.
	work := filepath.Join(e.c.Root, "work")
	dirs, err := os.ReadDir(work)
	if err != nil {
		return incomplete
	}
	saved := map[string]bool{}
	kept := 0
	for _, entry := range dirs {
		if !requestID.MatchString(entry.Name()) {
			return denied
		}
		root := e.workDir(entry.Name())
		if _, err := os.Lstat(image(root)); !os.IsNotExist(err) {
			kept++
		}
		if _, err := os.Lstat(coldImage(root)); !os.IsNotExist(err) {
			kept++
			if b, f := e.read(entry.Name()); f == nil && b.Operation == "dev_backup" && b.State == "completed" && b.Effect == "backup_verified" {
				saved[b.Revision] = true
			}
		}
	}
	needed := 1
	if e.c.AllowRestore {
		if op == "dev_apply" {
			needed += 2
		}
		heads, err := os.ReadDir(filepath.Join(e.c.Root, "heads"))
		if err != nil {
			return incomplete
		}
		for _, entry := range heads {
			name := strings.TrimSuffix(entry.Name(), ".json")
			if !idWithPrefix(name, "ws_") || entry.Name() != name+".json" {
				return denied
			}
			raw, err := readSmall(e.headFile(name), 4096)
			var current head
			if err != nil || json.Unmarshal(raw, &current) != nil || current.Workspace != name || e.revision(current) != current.Revision {
				return incomplete
			}
			if !current.Protected {
				continue
			}
			same := current.Workspace == h.Workspace
			if same && (op == "dev_apply" || op == "dev_restore") {
				continue
			}
			needed++
			rev := current.Revision
			if current.Staged {
				rev = current.Baseline
			}
			if !saved[rev] && !(same && op == "dev_backup") {
				needed++
			}
		}
	}
	if kept+needed > maxCopies {
		return quota
	}
	return nil
}
