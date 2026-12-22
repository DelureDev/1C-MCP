package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
)

type stub struct {
	current domain.Info
	calls   int
	fault   *domain.Fault
}

func (s *stub) Info(context.Context, string, string) (domain.Info, *domain.Fault) {
	s.calls++
	return s.current, s.fault
}

type startupReader struct {
	stub
	startup, infoBudget, readBudget time.Duration
	reads                           int
}

func (r *startupReader) Info(ctx context.Context, base, id string) (domain.Info, *domain.Fault) {
	deadline, _ := ctx.Deadline()
	r.infoBudget = time.Until(deadline)
	time.Sleep(r.startup)
	info, fault := r.stub.Info(ctx, base, id)
	if ctx.Err() != nil {
		return domain.Info{}, domain.Timeout
	}
	return info, fault
}

func (r *startupReader) Read(ctx context.Context, _, _ string, _ domain.Info, _ domain.Route, _ map[string]any) (map[string]any, *domain.Fault) {
	r.reads++
	deadline, _ := ctx.Deadline()
	r.readBudget = time.Until(deadline)
	return map[string]any{}, nil
}

func TestColdInfoDoesNotConsumeOperationBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := profile.New(profile.Analyst)
		b := p.Bases[0]
		info := domain.Info{Database: domain.Database{API: "1.0"}, User: b.User, Instance: b.Instance, Operations: []string{domain.Describe.Operation}}
		for _, tc := range []struct {
			caller, startup, info, read time.Duration
		}{
			{60, 11, 15, 10}, // Opening a cold infobase can outlast the operation budget.
			{6, 4, 6, 2},     // Both stages respect the original caller's deadline.
			{2, 4, 2, 0},     // A cancelled check must not start a read or a retry.
		} {
			r := &startupReader{stub: stub{current: info}, startup: tc.startup * time.Second}
			service := New(p, r)
			service.live = true
			ctx, cancel := context.WithTimeout(t.Context(), tc.caller*time.Second)
			result := service.Invoke(ctx, DescribeObject, map[string]any{"base_id": b.ID, "object": "Справочник.Товар", "limit": 1, "cursor": ""})
			cancel()
			if r.calls != 1 || r.infoBudget != tc.info*time.Second || r.readBudget != tc.read*time.Second ||
				(tc.read > 0 && (!result.OK || r.reads != 1)) || (tc.read == 0 && (result.Error != domain.Timeout || r.reads != 0)) {
				t.Fatalf("case %+v: info %v (%d), read %v (%d), error %v", tc, r.infoBudget, r.calls, r.readBudget, r.reads, result.Error)
			}
		}
	})
}

func TestRouting(t *testing.T) {
	for _, persona := range []string{"analyst", "accountant"} {
		p, err := profile.New(persona)
		if err != nil {
			t.Fatal(err)
		}
		r := new(stub)
		service := New(p, r)
		result := service.Call(t.Context(), List, "")
		text, _ := json.Marshal(result)
		if !result.OK || strings.Contains(string(text), "expected_") || strings.Contains(string(text), "demo_ut") != (persona == "analyst") {
			t.Fatal(string(text))
		}
		for _, pair := range [][2]string{{Info, ""}, {Info, "other"}, {List, "demo_bp"}, {"execute_query", "demo_bp"}} {
			if result := service.Call(t.Context(), pair[0], pair[1]); result.OK || result.Data != nil {
				t.Fatal(pair, result)
			}
		}
		if persona == "accountant" && service.Call(t.Context(), Info, "demo_ut").Error != domain.Unavailable {
			t.Fatal("hidden base visible")
		}
		if r.calls != 0 {
			t.Fatal("unexpected requests", r.calls)
		}
	}
}

func TestEveryReadRevalidatesIdentityAndVersion(t *testing.T) {
	p, _ := profile.New(profile.Analyst)
	b := p.Bases[0]
	original := domain.Info{Database: domain.Database{API: "1.0", Config: "Demo", Revision: "same"}, User: b.User, Instance: b.Instance, Operations: []string{}}
	for _, tool := range []string{Info, Capabilities, Permissions} {
		t.Run(tool, func(t *testing.T) {
			r := &stub{current: original}
			service := New(p, r)
			ok := service.Call(t.Context(), tool, b.ID)
			data, _ := json.Marshal(ok)
			if !ok.OK || strings.Contains(string(data), b.User) || strings.Contains(string(data), b.Instance) {
				t.Fatal(string(data))
			}
			for _, change := range []string{"user", "instance", "version", "forbidden"} {
				r.current = original
				want := domain.Changed
				switch change {
				case "user":
					r.current.User = "other"
				case "instance":
					r.current.Instance = "other"
				case "version":
					r.current.API = "2.0"
					want = domain.Version
				case "forbidden":
					r.fault = domain.Denied
					want = domain.Denied
				}
				res := service.Call(t.Context(), tool, b.ID)
				if res.OK || res.Data != nil || res.Error != want {
					t.Fatal(change, res)
				}
			}
			if r.calls != 5 {
				t.Fatal("stale context", r.calls)
			}
		})
	}
}

func TestNoPermissionCache(t *testing.T) {
	p, _ := profile.New(profile.Accountant)
	b := p.Bases[0]
	r := &stub{current: domain.Info{Database: domain.Database{API: "1.0", Revision: "same"}, User: b.User, Instance: b.Instance, Operations: []string{"metadata.search"}}}
	service := New(p, r)
	before := service.Call(t.Context(), Permissions, b.ID).Data.(map[string]any)
	r.current.Operations = []string{}
	after := service.Call(t.Context(), Permissions, b.ID).Data.(map[string]any)
	if before["operations"].([]string)[0] != "metadata.search" || len(after["operations"].([]string)) != 0 || r.calls != 2 {
		t.Fatal(before, after)
	}
}

type templateReader struct {
	body  map[string]any
	route domain.Route
}

func (r *templateReader) Read(_ context.Context, _, _ string, _ domain.Info, route domain.Route, body map[string]any) (map[string]any, *domain.Fault) {
	r.body = body
	r.route = route
	return body, nil
}
func TestTablePartRequiresExtensionAndGrant(t *testing.T) {
	for version, supported := range map[string]bool{
		"0.3.0-demo": true, "0.3.0-local": false, "0.4.0-pilot": false, "0.5.0-pilot": true,
		"0.5.0-local": true, "0.10.0-pilot": true, "1.0.0": true, "": false,
	} {
		i := domain.Info{Database: domain.Database{CFE: version}}
		if enabled(TablePart, i, "") {
			t.Fatal("enabled without grant", version)
		}
		i.Operations = []string{domain.Execute.Operation}
		if enabled(TablePart, i, "") != supported || !enabled(ObjectData, i, "") {
			t.Fatal("wrong extension capability", version)
		}
	}
}

func TestTablePartTemplate(t *testing.T) {
	r := &templateReader{}
	args := map[string]any{"reference": map[string]any{"type": "reference", "object": "Документ.NAME", "id": "11111111-1111-4111-8111-111111111111"}, "section": "SECTION", "fields": []string{"Номенклатура", "Цена"}, "after_line": 7, "max_rows": 2}
	_, fault := readTemplate(t.Context(), r, "id", TablePart, "base", domain.Info{}, args)
	expected := "ВЫБРАТЬ РАЗРЕШЕННЫЕ Т.НомерСтроки, Т.Номенклатура, Т.Цена ИЗ Документ.NAME.SECTION КАК Т ГДЕ Т.Ссылка = &Ссылка И Т.НомерСтроки > &После УПОРЯДОЧИТЬ ПО Т.НомерСтроки"
	if fault != nil || r.route != domain.Execute || r.body["query"] != expected {
		t.Fatal(fault, r.body)
	}
	raw, _ := json.Marshal(r.body["parameters"])
	if !strings.Contains(string(raw), `"type":"number","value":"7"`) {
		t.Fatal(string(raw))
	}
	args["fields"] = []string{"номерстроки", "Номенклатура", "Цена"}
	if _, f := readTemplate(t.Context(), r, "id", TablePart, "base", domain.Info{}, args); f != nil || r.body["query"] != expected {
		t.Fatal(f, r.body)
	}
	for _, fields := range [][]string{{"Цена", "цена"}, {"НомерСтроки", "номерстроки"}, {"Цена.Путь"}} {
		args["fields"] = fields
		if _, f := readTemplate(t.Context(), r, "id", TablePart, "base", domain.Info{}, args); f == nil {
			t.Fatal(fields)
		}
	}
}

func TestConfiguredQueryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := profile.New(profile.Analyst)
		b := p.Bases[0]
		seconds := 60
		for _, tool := range []string{Validate, Execute, DescribeObject} {
			for _, caller := range []time.Duration{90, 3} {
				info := domain.Info{Database: domain.Database{API: "1.0"}, User: b.User, Instance: b.Instance, Operations: []string{domain.Validate.Operation, domain.Execute.Operation, domain.Describe.Operation}, Limits: domain.Limits{QueryTimeoutSeconds: &seconds}}
				r := &startupReader{stub: stub{current: info}}
				service := New(p, r)
				service.live = true
				ctx, cancel := context.WithTimeout(t.Context(), caller*time.Second)
				args := map[string]any{"base_id": b.ID, "query": "SELECT ALLOWED A FROM B", "parameters": []any{}, "max_rows": 1}
				if tool == DescribeObject {
					args = map[string]any{"base_id": b.ID, "object": "X.Y", "limit": 1, "cursor": ""}
				}
				result := service.Invoke(ctx, tool, args)
				cancel()
				want := 60 * time.Second
				if tool == DescribeObject {
					want = 10 * time.Second
				}
				want = min(want, caller*time.Second)
				if !result.OK || r.readBudget != want {
					t.Fatalf("%s: budget %v want %v fault %v", tool, r.readBudget, want, result.Error)
				}
			}
		}
	})
}

func (r *startupReader) QueriesEnabled() bool { return true }
