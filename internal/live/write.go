package live

import (
	"context"
	"onec-mcp/internal/domain"
	"slices"
)

func (r *Reader) WritesEnabled() bool { return r.AllowWrites }
func (r *Reader) Write(ctx context.Context, base, id string, i domain.Info, body map[string]any) (map[string]any, *domain.Fault) {
	if !r.AllowWrites || !slices.Contains(i.Operations, "write") {
		return nil, domain.Denied
	}
	c, b, f := r.client(base)
	if f != nil {
		return nil, f
	}
	if i.Instance != b.Instance || i.User != b.User {
		return nil, domain.Changed
	}
	return c.Write(ctx, id, i, body)
}
