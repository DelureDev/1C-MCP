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
	start, end, token, fault := Window(s, scope, p, len(items), nil)
	if fault != nil {
		return nil, "", fault
	}
	batch := items[start:end]
	if batch == nil {
		batch = []T{}
	}
	return batch, token, nil
}

// Offset lets a streaming consumer retain only the requested page. Window
// repeats the check so eviction during a long scan fails closed.
func (s *Store) Offset(scope Scope, p domain.Page) (int, *domain.Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.offset(scope, p)
}

func (s *Store) offset(scope Scope, p domain.Page) (int, *domain.Fault) {
	if p.Limit < 1 || p.Limit > 50 {
		return 0, domain.Invalid
	}
	if p.Cursor == "" {
		return 0, nil
	}
	pos, ok := s.points[p.Cursor]
	if !ok || pos.scope != scope {
		return 0, domain.Changed
	}
	return pos.offset, nil
}

// Window advances only past complete emitted items. A caller may use a byte
// budget in addition to the item limit. The callback must not re-enter Store.
func Window(s *Store, scope Scope, p domain.Page, count int, emit func(int) bool) (int, int, string, *domain.Fault) {
	if count < 0 {
		return 0, 0, "", domain.Invalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	start, fault := s.offset(scope, p)
	if fault != nil {
		return 0, 0, "", fault
	}
	if p.Cursor != "" && start >= count {
		return 0, 0, "", domain.Changed
	}
	end := start + min(p.Limit, count-start)
	if emit != nil {
		for i := start; i < end; i++ {
			if !emit(i) {
				if i == start {
					return 0, 0, "", domain.TooLarge
				}
				end = i
				break
			}
		}
	}
	if end == count {
		return start, end, "", nil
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
	return start, end, token, nil
}
