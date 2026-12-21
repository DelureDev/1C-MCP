package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"onec-mcp/internal/app"
	"onec-mcp/internal/profile"
)

// WriteClients emits mergeable snippets only. The client decides how to approve
// individual tools. No user identity, endpoint or secret belongs in a snippet.
func WriteClients(out io.Writer, exe, config, dir string, live, queries bool) error {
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
		tools = app.LiveTools(queries)
	}
	args := []string{"serve", "--stdio", "--config", config}
	if queries {
		args = append(args, "--allow-queries")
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
	if err = profile.SaveNew(filepath.Join(target, HostFile), clientFragment(server, tools)); err != nil {
		return err
	}
	fmt.Fprintf(out, "Примеры для Claude Desktop, Cursor, Codex и AgentPort сохранены в %s\n", target)
	return nil
}
