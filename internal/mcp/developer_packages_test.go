package mcp

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type fullDeveloper struct{ fakeDeveloper }

func (s fullDeveloper) Tools() []string {
	return append(s.fakeDeveloper.Tools(), "dev_project", "dev_build", "dev_test", "dev_backup", "dev_prepare_apply", "dev_apply", "dev_restore")
}

func TestDeveloperNewToolsRequireExplicitPrivilegesAndExactFields(t *testing.T) {
	server, err := NewDeveloper(fullDeveloper{})
	if err != nil {
		t.Fatal(err)
	}
	c, s := sdk.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "development-test", Version: "1"}, nil).Connect(t.Context(), c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(list.Tools) != 15 {
		t.Fatal("expected 15 tools")
	}
	for _, tool := range list.Tools {
		switch tool.Name {
		case "dev_project", "dev_build", "dev_test", "dev_backup", "dev_prepare_apply", "dev_apply", "dev_restore":
			if tool.Annotations == nil || tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint == nil ||
				*tool.Annotations.DestructiveHint != (tool.Name == "dev_apply" || tool.Name == "dev_restore" || tool.Name == "dev_test") {
				t.Fatal(tool.Name, tool.Annotations)
			}
		}
	}
	id, sha := "abff0877-afdf-4943-8c76-04d110880ac0", strings.Repeat("a", 64)
	base := map[string]any{"target_id": "ut", "request_id": id, "workspace_id": "ws_" + id, "revision": sha}
	common := map[string]any{"prepared_id": "prepared_" + id, "approval_sha256": sha}
	for _, tc := range []struct {
		name   string
		fields map[string]any
		ok     bool
	}{
		{"dev_project", map[string]any{"kind": "erf", "files": []any{map[string]any{"path": "Пример.xml", "text": strings.Repeat("a", 70000)}}}, true},
		{"dev_project", map[string]any{"kind": "exe", "files": []any{map[string]any{"path": "Пример.xml", "text": "x"}}}, false},
		{"dev_build", map[string]any{"project_id": "project_" + id, "source_sha256": sha}, true},
		{"dev_build", map[string]any{"project_id": "project_" + id, "source_sha256": sha, "out": "SECRET"}, false},
		{"dev_test", map[string]any{"suite_id": "orders"}, true},
		{"dev_test", map[string]any{"suite_id": "prices", "artifact_id": "artifact_" + id, "artifact_sha256": sha}, true},
		{"dev_test", map[string]any{"suite_id": "prices", "artifact_id": "artifact_" + id}, false},
		{"dev_test", map[string]any{"suite_id": "prices", "script": "SECRET"}, false},
		{"dev_backup", nil, true}, {"dev_backup", map[string]any{"directory": "SECRET"}, false},
		{"dev_prepare_apply", map[string]any{"kind": "configuration", "backup_id": "backup_" + id, "check_job_id": "job_" + id}, true},
		{"dev_prepare_apply", map[string]any{"kind": "configuration", "backup_id": "backup_" + id}, false},
		{"dev_prepare_apply", map[string]any{"kind": "restore", "backup_id": "backup_" + id, "restore_id": "backup_" + id}, true},
		{"dev_prepare_apply", map[string]any{"kind": "cfe", "backup_id": "backup_" + id, "artifact_id": "artifact_" + id, "artifact_sha256": sha}, true},
		{"dev_prepare_apply", map[string]any{"kind": "cfe", "backup_id": "backup_" + id, "artifact_id": "artifact_" + id, "artifact_sha256": sha, "check_job_id": "job_" + id}, false},
		{"dev_apply", common, true}, {"dev_restore", common, true},
		{"dev_apply", map[string]any{"approved": true, "prepared_id": "prepared_" + id, "approval_sha256": sha}, false},
	} {
		body := maps.Clone(base)
		maps.Copy(body, tc.fields)
		res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: tc.name, Arguments: body})
		if err != nil {
			t.Fatal(tc.name, err)
		}
		b, _ := json.Marshal(res)
		if res.IsError == tc.ok || strings.Contains(string(b), "SECRET") {
			t.Fatalf("%s wanted %t got %.200s", tc.name, tc.ok, b)
		}
	}
}
