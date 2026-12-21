package source

import (
	"testing"

	"onec-mcp/internal/domain"
)

func TestVersionAndGrant(t *testing.T) {
	info := domain.Info{Database: domain.Database{Revision: "v1"}, Instance: "A", User: "analyst", Operations: []string{"metadata.describe"}}
	idx := New(info.Context(), "Документ.Тест", "Модуль", "Процедура Чтение()\n    // Код\nКонецПроцедуры")
	if idx.Status(info) != "ready" {
		t.Fatal(idx.Status(info))
	}
	req := Request{Module: idx.ID, Procedure: "ЧТЕНИЕ", Page: domain.Page{Limit: 1}}
	res, err := idx.Read(info, "get_procedure", req)
	if err != nil || res["next_cursor"] == "" {
		t.Fatal(err, res)
	}
	for _, change := range []struct {
		status string
		mutate func(*domain.Info)
	}{
		{"absent", func(i *domain.Info) { i.Instance = "B" }},
		{"denied", func(i *domain.Info) { i.User = "other" }},
		{"stale", func(i *domain.Info) { i.Revision = "v2" }},
		{"denied", func(i *domain.Info) { i.Operations = nil }},
	} {
		modified := info
		change.mutate(&modified)
		if idx.Status(modified) != change.status {
			t.Fatal(change.status)
		}
		if result, fault := idx.Read(modified, "get_procedure", req); result != nil || fault != domain.SourceUnavailable {
			t.Fatal(change.status, fault)
		}
	}
	req.Module = "../other.bsl"
	if result, fault := idx.Read(info, "get_module", req); fault != domain.Missing || result != nil {
		t.Fatal(result, fault)
	}
}
