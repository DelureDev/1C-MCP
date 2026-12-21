package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"onec-mcp/internal/app"
	"onec-mcp/internal/auditlog"
	"onec-mcp/internal/demo"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/live"
	"onec-mcp/internal/mcp"
	"onec-mcp/internal/profile"
	"onec-mcp/internal/setup"
)

const usage = `1C MCP · локальный сервер для 1С
  1c-mcp                                   мастер демоподключения
  1c-mcp setup --demo analyst|accountant [--dir каталог]
  1c-mcp connect --base идентификатор --label название --url https://сервер/публикация --instance UUID --dir абсолютный-каталог
  1c-mcp doctor --config абсолютный-путь-к-profile.json
  1c-mcp clients --config абсолютный-путь-к-profile.json --dir каталог [--allow-queries]
  1c-mcp serve --stdio --config абсолютный-путь-к-profile.json [--allow-queries]
  1c-mcp version`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return setup.Wizard(ctx, in, out, exe)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	bad := errors.New(usage)
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprintln(out, usage)
		return nil
	case "version", "--version":
		fmt.Fprintln(out, mcp.Version)
		return nil
	case "setup":
		persona := flags.String("demo", "", "")
		dir := flags.String("dir", "", "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *persona == "" {
			return bad
		}
		return setup.Create(ctx, out, *persona, *dir, exe)
	case "clients":
		config := flags.String("config", "", "")
		dir := flags.String("dir", "", "")
		queries := flags.Bool("allow-queries", false, "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *config == "" || *dir == "" {
			return bad
		}
		p, err := profile.Load(*config)
		if err != nil {
			return err
		}
		return setup.WriteClients(out, exe, *config, *dir, p.Format == profile.LiveFormat, *queries)
	case "connect":
		base := flags.String("base", "", "")
		label := flags.String("label", "", "")
		url := flags.String("url", "", "")
		instance := flags.String("instance", "", "")
		dir := flags.String("dir", "", "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return bad
		}
		if err := live.Connect(ctx, *dir, *base, *label, *url, *instance); err != nil {
			return err
		}
		fmt.Fprintln(out, "Подключение сохранено:", filepath.Join(*dir, "profile.json"))
		return nil
	case "serve", "doctor":
		config := flags.String("config", "", "")
		var stdio, capture, queries, allowQueries bool
		if args[0] == "serve" {
			flags.BoolVar(&stdio, "stdio", false, "")
			flags.BoolVar(&allowQueries, "allow-queries", false, "")
			flags.BoolVar(&queries, "capture-demo-queries", false, "")
			flags.BoolVar(&capture, "capture-demo-results", false, "")
		}
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *config == "" || (args[0] == "serve" && !stdio) {
			return bad
		}
		p, err := profile.Load(*config)
		if err != nil {
			return err
		}
		if allowQueries && p.Format != profile.LiveFormat {
			return bad
		}
		if p.Format == profile.LiveFormat {
			if capture || queries {
				return errors.New("запись деморезультатов запрещена для реальных подключений")
			}
			transport := live.Transport()
			defer transport.CloseIdleConnections()
			reader := &live.Reader{Profile: p, Store: live.NativeStore{}, Transport: transport, AllowQueries: allowQueries}
			service := app.New(p, reader)
			if args[0] == "doctor" {
				failed := false
				for _, b := range p.LiveBases {
					r := service.Call(ctx, app.Info, b.ID)
					if !r.OK {
						fmt.Fprintln(out, b.ID, r.Error.Code, r.CallID)
						failed = true
						continue
					}
					fmt.Fprintln(out, b.ID, "HTTPS и привязка проверены")
				}
				if failed {
					return errors.New("проверка подключения не пройдена")
				}
				return nil
			}
			log, e := auditlog.Open(filepath.Join(filepath.Dir(*config), "calls.jsonl"), "live")
			if e != nil {
				return domain.Transport
			}
			defer log.Close()
			server, e := mcp.New(service, log)
			if e != nil {
				return e
			}
			return server.Run(ctx, &sdk.StdioTransport{})
		}
		if args[0] == "doctor" {
			return setup.Doctor(ctx, out, p)
		}
		log, err := auditlog.Open(filepath.Join(filepath.Dir(*config), "calls.jsonl"), p.Persona)
		if err != nil {
			return errors.New("не удалось открыть журнал профиля")
		}
		defer log.Close()
		if capture || queries {
			captureFile := log.CaptureDemo
			if queries {
				captureFile = log.CaptureQueries
			}
			if err := captureFile(filepath.Join(filepath.Dir(*config), "demo-results.jsonl")); err != nil {
				return errors.New("не удалось создать новый файл результатов демотеста")
			}
		}
		reader := demo.New(p.Persona, log.HTTP)
		defer reader.Close()
		server, err := mcp.New(app.New(p, reader), log)
		if err != nil {
			return err
		}
		return server.Run(ctx, &sdk.StdioTransport{})
	default:
		return bad
	}
}
