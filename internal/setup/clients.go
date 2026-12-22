package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"onec-mcp/internal/analysis"
	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
	"onec-mcp/internal/source"
)

// WriteClients emits mergeable snippets only. The client decides how to approve
// individual tools. No user identity, endpoint or secret belongs in a snippet.
func WriteClients(out io.Writer, exe, config, dir string, live, queries, writes bool) error {
	return WriteConfiguredClients(out, exe, config, dir, live, queries, writes, false, "")
}

func WriteConfiguredClients(out io.Writer, exe, config, dir string, live, queries, writes, reads bool, exportDir string, sources ...string) error {
	if len(sources) > 0 {
		if !live {
			return errors.New("--sources применим только к HTTPS-профилю")
		}
		p, err := profile.Load(config)
		if err != nil {
			return err
		}
		var bindings []domain.Binding
		for _, b := range p.LiveBases {
			bindings = append(bindings, b.Binding)
		}
		if err = source.Open(sources).ValidateBindings(bindings); err != nil {
			return err
		}
	}
	if reads && !live {
		return errors.New("--allow-analysis применим только к HTTPS-профилю")
	}
	if exportDir != "" {
		if !reads {
			return errors.New("--export-dir требует --allow-analysis")
		}
		if err := analysis.CheckDir(exportDir); err != nil {
			return err
		}
	}
	if writes && !live {
		return errors.New("--allow-writes применим только к HTTPS-профилю")
	}
	if queries && !live {
		return errors.New("--allow-queries применим только к HTTPS-профилю")
	}
	if !filepath.IsAbs(exe) || !filepath.IsAbs(config) {
		return errors.New("нужны абсолютные пути к EXE и профилю")
	}
	target, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	tools := app.Tools()
	if live {
		tools = app.ConfiguredTools(queries, writes, reads, exportDir != "")
	}
	args := []string{"serve", "--stdio", "--config", config}
	if len(sources) > 0 {
		tools = append(tools, source.Tools()...)
		for _, path := range sources {
			args = append(args, "--sources", path)
		}
	}
	if queries {
		args = append(args, "--allow-queries")
	}
	if reads {
		args = append(args, "--allow-analysis")
		if exportDir != "" {
			args = append(args, "--export-dir", exportDir)
		}
	}
	if writes {
		args = append(args, "--allow-writes")
	}
	server := map[string]any{"command": exe, "args": args}
	settings := map[string]any{"mcpServers": map[string]any{"onec": server}}
	if err = os.MkdirAll(target, 0700); err != nil {
		return err
	}
	for _, name := range []string{"claude-desktop.json", "cursor.json"} {
		if err = profile.SaveNew(filepath.Join(target, name), settings); err != nil {
			return err
		}
	}
	// JSON-quoted paths and arrays of strings are also TOML basic strings/arrays.
	command, err := json.Marshal(exe)
	if err != nil {
		return err
	}
	argv, err := json.Marshal(args)
	if err != nil {
		return err
	}
	toml := fmt.Sprintf("[mcp_servers.onec]\ncommand = %s\nargs = %s\n", command, argv)
	if err = profile.SaveFile(filepath.Join(target, "codex.toml"), []byte(toml)); err != nil {
		return err
	}
	if err = profile.SaveNew(filepath.Join(target, HostFile), writeClientFragment(server, tools, writes)); err != nil {
		return err
	}
	fmt.Fprintf(out, "Примеры для Claude Desktop, Cursor, Codex и AgentPort сохранены в %s\n", target)
	return nil
}
