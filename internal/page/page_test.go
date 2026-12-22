package page

import (
	"onec-mcp/internal/domain"
	"testing"
)

func TestCursorContext(t *testing.T) {
	store := new(Store)
	original := Scope{Context: domain.Context{Instance: "a", User: "reader", Revision: "v1"}, Operation: "metadata.search", Text: "кот", Kind: "Документ"}
	items := []int{1, 2, 3}
	req := domain.Page{Limit: 1}
	_, cursor, err := Slice(store, original, req, items)
	if err != nil || cursor == "" {
		t.Fatal(err)
	}
	req.Cursor = cursor
	for _, change := range []func(*Scope){
		func(s *Scope) { s.Context.Instance = "b" }, func(s *Scope) { s.Context.User = "other" },
		func(s *Scope) { s.Context.Revision = "v2" }, func(s *Scope) { s.Operation = "other" },
		func(s *Scope) { s.Text = "кит" }, func(s *Scope) { s.Kind = "Отчет" },
		func(s *Scope) { s.Object = "new" }, func(s *Scope) { s.Relation = "incoming" },
	} {
		other := original
		change(&other)
		if data, _, err := Slice(store, other, req, items); err != domain.Changed || data != nil {
			t.Fatal(other, err)
		}
	}
	if part, _, err := Slice(store, original, req, items); err != nil || len(part) != 1 || part[0] != 2 {
		t.Fatal(part, err)
	}
	for range 512 {
		Slice(store, original, domain.Page{Limit: 1}, items)
	}
	if _, _, err := Slice(store, original, req, items); err != domain.Changed {
		t.Fatal("expired token accepted")
	}
}

func TestWindowUsesActualEmittedSize(t *testing.T) {
	store := new(Store)
	scope := Scope{Operation: "source"}
	p := domain.Page{Limit: 10}
	start, end, next, fault := Window(store, scope, p, 7, func(i int) bool { return i < 2 })
	if fault != nil || start != 0 || end != 2 || next == "" {
		t.Fatal(start, end, fault)
	}
	p.Cursor = next
	if n, f := store.Offset(scope, p); f != nil || n != 2 {
		t.Fatal(n, f)
	}
	if _, _, _, f := Window(store, scope, p, 7, func(int) bool { return false }); f != domain.TooLarge {
		t.Fatal(f)
	}
	start, end, next, fault = Window(store, scope, p, 7, nil)
	if fault != nil || start != 2 || end != 7 || next != "" {
		t.Fatal(start, end, fault)
	}
	if _, _, _, f := Window(store, scope, p, 2, nil); f != domain.Changed {
		t.Fatal(f)
	}
	if _, _, _, f := Window(store, scope, p, -1, nil); f != domain.Invalid {
		t.Fatal(f)
	}
}
