// Package page manages opaque, bounded, in-memory cursors. No result rows or
// permissions are cached. Callers reconstruct the authorized view every time.
package page

import (
	"sync"

	"onec-mcp/internal/domain"
)

type Scope struct {
	Context                                 domain.Context
	Operation, Text, Kind, Object, Relation string
}
type position struct {
	scope  Scope
	offset int
}

type Store struct {
	mu     sync.Mutex
	points map[string]position
	order  []string
}

func Slice[T any](s *Store, scope Scope, p domain.Page, items []T) ([]T, string, *domain.Fault) {
	if p.Limit < 1 || p.Limit > 50 {
		return nil, "", domain.Invalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	start := 0
	if p.Cursor != "" {
		pos, ok := s.points[p.Cursor]
		if !ok || pos.scope != scope || pos.offset >= len(items) {
			return nil, "", domain.Changed
		}
		start = pos.offset
	}
	end := min(start+p.Limit, len(items))
	batch := items[start:end]
	if batch == nil {
		batch = []T{}
	}
	if end == len(items) {
		return batch, "", nil
	}
	if s.points == nil {
		s.points = make(map[string]position)
	}
	if len(s.order) >= 512 {
		delete(s.points, s.order[0])
		s.order = s.order[1:]
	}
	token := domain.CallID()
	s.order = append(s.order, token)
	s.points[token] = position{scope, end}
	return batch, token, nil
}
