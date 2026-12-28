package developer

import (
	"context"
	"path/filepath"
)

// Centralize the distinction between an expendable image and a checked-out
// personal one. Verification always starts from the original sealed bytes.
func (e *Engine) discardWork(root string) {
	if !e.c.Personal {
		discardImage(root)
	}
}

func (e *Engine) freshVerification(ctx context.Context, d *driver, second string, h head) *fault {
	if e.c.Personal {
		l, f := e.readLoan()
		if f != nil || l.Request != filepath.Base(d.root) || l.Image != h.Image {
			return needRecovery
		}
		p, f := e.readPoint("rolling")
		if f != nil {
			return f
		}
		if f = e.rewind(ctx, image(d.root), p, h.Image); f != nil {
			return f
		}
		return e.relocate(ctx, l, image(d.root), image(second), h.Image)
	}
	if _, err := copyImage(ctx, image(e.workDir(h.Request)), image(second), h.Image); err != nil {
		return stale
	}
	return nil
}
