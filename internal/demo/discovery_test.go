package demo

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
)

func testService(t *testing.T, persona string) *app.Service {
	t.Helper()
	p, err := profile.New(persona)
	if err != nil {
		t.Fatal(err)
	}
	r := New(persona, nil)
	t.Cleanup(r.Close)
	return app.New(p, r)
}

func params(base string, extra ...string) map[string]any {
	m := map[string]any{"base_id": base, "cursor": "", "limit": 50}
	for i := 0; i < len(extra); i += 2 {
		m[extra[i]] = extra[i+1]
	}
	return m
}

func invoke(t *testing.T, s *app.Service, tool string, args map[string]any) map[string]any {
	t.Helper()
	got := s.Invoke(t.Context(), tool, args)
	if !got.OK || got.Error != nil {
		t.Fatalf("%s failed %+v: %v", tool, args, got.Error)
	}
	return got.Data.(map[string]any)
}

func TestCatalogPagingAndSynonyms(t *testing.T) {
	s := testService(t, profile.Analyst)
	for _, base := range []string{"demo_ut", "demo_bp"} {
		request := params(base, "kind", "")
		all := invoke(t, s, app.ListMetadata, request)["items"].([]any)
		if len(all) < 9 {
			t.Fatal("empty catalog")
		}
		request["limit"] = 1
		var names []string
		for i := range len(all) {
			data := invoke(t, s, app.ListMetadata, request)
			got := data["items"].([]any)
			if len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(all[i]) {
				t.Fatal("page mismatch", got)
			}
			names = append(names, got[0].(map[string]any)["object"].(string))
			request["cursor"] = data["next_cursor"]
		}
		if request["cursor"] != "" || !slices.IsSorted(names) || len(slices.Compact(names)) != len(all) {
			t.Fatal(names)
		}
	}
	found := invoke(t, s, app.SearchMetadata, params("demo_ut", "kind", "справочник", "text", "АсСОРТИМЕНТ"))["items"].([]any)
	if len(found) != 1 || found[0].(map[string]any)["object"] != sku {
		t.Fatal(found)
	}
	if len(invoke(t, s, app.SearchMetadata, params("demo_bp", "kind", "", "text", "ассортимент"))["items"].([]any)) != 0 {
		t.Fatal("cross-base synonym")
	}
}

func TestScopedCursorAndReusedNames(t *testing.T) {
	s := testService(t, profile.Analyst)
	query := params("demo_ut", "object", sku)
	query["limit"] = 1
	first := invoke(t, s, app.DescribeObject, query)
	cursor := first["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("no cursor")
	}
	for _, args := range []map[string]any{params("demo_bp", "object", sku), params("demo_ut", "object", dispatch)} {
		args["cursor"] = cursor
		got := s.Invoke(t.Context(), app.DescribeObject, args)
		if got.Error != domain.Changed || got.Data != nil {
			t.Fatal(got)
		}
	}
	for _, base := range []string{"demo_ut", "demo_bp", "demo_ut"} {
		got := fmt.Sprint(invoke(t, s, app.DescribeObject, params(base, "object", sku)))
		if strings.Contains(got, "БазоваяЕдиница") != (base == "demo_ut") || strings.Contains(got, "ЕдиницаУчета") != (base == "demo_bp") {
			t.Fatal(got)
		}
	}
	args := params("demo_ut", "object", sku, "relation", "incoming")
	args["limit"] = 1
	args["cursor"] = invoke(t, s, app.Relations, args)["next_cursor"]
	args["relation"] = "outgoing"
	if got := s.Invoke(t.Context(), app.Relations, args); got.Error != domain.Changed {
		t.Fatal(got)
	}
}

func TestClosedReferencesAndPermissions(t *testing.T) {
	s := testService(t, profile.Accountant)
	const marker = "ЦентрыОтветственности"
	const hidden = "Справочник." + marker
	all := invoke(t, s, app.ListMetadata, params("demo_bp", "kind", ""))
	for _, item := range all["items"].([]any) {
		name := item.(map[string]any)["object"].(string)
		for _, read := range []struct {
			tool string
			args map[string]any
		}{
			{app.DescribeObject, params("demo_bp", "object", name)},
			{app.Relations, params("demo_bp", "object", name, "relation", "outgoing")},
			{app.Relations, params("demo_bp", "object", name, "relation", "incoming")},
			{app.Recorders, params("demo_bp", "object", name)},
		} {
			data := invoke(t, s, read.tool, read.args)
			raw, _ := json.Marshal(data)
			if strings.Contains(string(raw), marker) || strings.Contains(string(raw), "ОтветственныйЦентр") {
				t.Fatal(string(raw))
			}
		}
	}
	for _, name := range []string{hidden, "Справочник.Несуществующий"} {
		res := s.Invoke(t.Context(), app.DescribeObject, params("demo_bp", "object", name))
		if res.Error != domain.Missing || res.Data != nil {
			t.Fatal(res)
		}
	}
	analyst := testService(t, profile.Analyst)
	invoke(t, analyst, app.DescribeObject, params("demo_bp", "object", hidden))
	if got := s.Invoke(t.Context(), app.ReportSchema, params("demo_bp", "object", "Отчет.НатуральнаяРеализация")); got.Error != domain.Denied {
		t.Fatal(got)
	}
}

func TestReportAndRecorders(t *testing.T) {
	s := testService(t, profile.Analyst)
	for base, reg := range map[string]string{"demo_ut": deliveries, "demo_bp": entries} {
		rec := invoke(t, s, app.Recorders, params(base, "object", reg))
		if rec["relation"] != "recorders" || len(rec["items"].([]any)) != 2 {
			t.Fatal(rec)
		}
		reports := invoke(t, s, app.ListReports, params(base, "text", ""))
		name := reports["items"].([]any)[0].(map[string]any)["object"].(string)
		args := params(base, "object", name)
		args["limit"] = 1
		types := map[string]bool{}
		for i := 0; i < 20; i++ {
			data := invoke(t, s, app.ReportSchema, args)
			part := data["items"].([]any)[0].(map[string]any)
			kind := part["kind"].(string)
			types[kind] = true
			if kind == "dataset" && !strings.Contains(part["description"].(string), reg) {
				t.Fatal("wrong register")
			}
			args["cursor"] = data["next_cursor"]
			if args["cursor"] == "" {
				break
			}
		}
		if args["cursor"] != "" || len(types) != 4 {
			t.Fatal(types)
		}
		if res := s.Invoke(t.Context(), app.DescribeReport, params(base, "object", sku)); res.Error != domain.Missing {
			t.Fatal(res)
		}
	}
}
