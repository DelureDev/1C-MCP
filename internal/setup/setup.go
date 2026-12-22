// Package setup prepares a private synthetic profile and a host configuration fragment.
package setup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"onec-mcp/internal/app"
	"onec-mcp/internal/demo"
	"onec-mcp/internal/profile"
)

const ProfileFile = "profile.json"
const HostFile = "agentport.json"

// Only non-secret, absolute paths are passed to AgentPort. The host merges the
// fragment into its trusted configuration and supplies its own approval handler.
func Fragment(exe, path string) map[string]any {
	return fragmentFor(exe, path, app.Tools())
}

func fragmentFor(exe, path string, tools []string) map[string]any {
	return clientFragment(map[string]any{"command": exe, "args": []string{"serve", "--stdio", "--config", path}}, tools)
}

func clientFragment(server map[string]any, tools []string) map[string]any {
	permissions := map[string]string{}
	for _, t := range tools {
		permissions["onec."+t] = "ask"
	}
	return map[string]any{
		"mcpServers":  map[string]any{"onec": server},
		"permissions": permissions,
	}
}

func Doctor(ctx context.Context, out io.Writer, p profile.Profile) error {
	reader := demo.New(p.Persona, nil)
	defer reader.Close()
	service := app.New(p, reader)
	fmt.Fprintf(out, "Демонстрационный профиль %s. Реальные базы не используются.\n", p.Persona)
	var failed bool
	for _, b := range p.Bases {
		result := service.Call(ctx, app.Info, b.ID)
		if !result.OK {
			fmt.Fprintf(out, "  [!] %s · %s · %s\n", b.ID, result.Error, result.CallID)
			failed = true
			continue
		}
		fmt.Fprintf(out, "  [OK] %s · %s · HTTPS /info · привязка подтверждена\n", b.ID, b.Label)
	}
	if failed {
		return errors.New("проверка подключения не пройдена")
	}
	return nil
}

func Create(ctx context.Context, out io.Writer, persona, dir, exe string) error {
	p, err := profile.New(persona)
	if err != nil {
		return err
	}
	if dir == "" {
		root, e := os.UserConfigDir()
		if e != nil {
			return e
		}
		dir = filepath.Join(root, "OneCMCP", "demo", p.Persona)
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err = Doctor(ctx, out, p); err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, ProfileFile)
	if err = profile.SaveNew(path, p); err != nil {
		return err
	}
	host := filepath.Join(dir, HostFile)
	// A 1А or 1Б fragment generated for this exact executable is still valid.
	// New MCP tools default to ask. Never overwrite user-edited policies.
	previous, _ := json.MarshalIndent(fragmentFor(exe, path, []string{app.List, app.Info, app.Capabilities, app.Permissions}), "", "  ")
	discovery, _ := json.MarshalIndent(fragmentFor(exe, path, app.Tools()[:15]), "", "  ")
	old, readErr := os.ReadFile(host)
	if readErr != nil || (!bytes.Equal(bytes.TrimSpace(old), previous) && !bytes.Equal(bytes.TrimSpace(old), discovery)) {
		if err = profile.SaveNew(host, Fragment(exe, path)); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "\nПрофиль сохранён в %s\nНастройки для приложения с AgentPort в %s\n", path, host)
	return WriteClients(out, exe, path, filepath.Join(dir, "clients"), false, false, false)
}

func Wizard(ctx context.Context, in io.Reader, out io.Writer, exe string) error {
	fmt.Fprintln(out, "1C MCP · мастер демоподключения\n\n1   Аналитик       Управление торговлей и Бухгалтерия\n2   Бухгалтер      Только Бухгалтерия\n0   Выход")
	reader := bufio.NewScanner(in)
	for {
		fmt.Fprint(out, "\nВыберите профиль [1/2/0] → ")
		if !reader.Scan() {
			return reader.Err()
		}
		var persona string
		switch strings.TrimSpace(reader.Text()) {
		case "0":
			return nil
		case "1":
			persona = profile.Analyst
		case "2":
			persona = profile.Accountant
		default:
			continue
		}
		err := Create(ctx, out, persona, "", exe)
		if err != nil {
			fmt.Fprintln(out, "Не удалось завершить настройку.", err)
		}
		fmt.Fprintln(out, "\nНажмите Enter, чтобы закрыть мастер.")
		reader.Scan()
		return err
	}
}
