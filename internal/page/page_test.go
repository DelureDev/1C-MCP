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
