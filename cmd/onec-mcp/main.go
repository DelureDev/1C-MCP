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
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"onec-mcp/internal/app"
	"onec-mcp/internal/auditlog"
	"onec-mcp/internal/demo"
	"onec-mcp/internal/developer"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/live"
	"onec-mcp/internal/mcp"
	"onec-mcp/internal/profile"
	"onec-mcp/internal/setup"
	"onec-mcp/internal/source"
)

const usage = `1C MCP · локальный сервер для 1С
  1c-mcp                                   мастер демоподключения
  1c-mcp setup --demo analyst|accountant [--dir каталог]
  1c-mcp connect --base идентификатор --label название --url https://сервер/публикация --instance UUID --dir абсолютный-каталог
  1c-mcp doctor --config абсолютный-путь-к-profile.json
  1c-mcp dev-pin-parent --config developer.json --form имя-формы [--revoke]
  1c-mcp dev-pin-extension --config developer.json --name имя [--uuid UUID --sha256 хеш-выгрузки | --revoke]
  1c-mcp dev-pin-suite --config developer.json --id имя [--kind вид --exe путь --sha256 хеш --context контекст | --revoke]
  1c-mcp dev-tidy --config developer.json
  1c-mcp dev-recover --config developer.json --request UUID --image-sha256 контрольная-сумма
  1c-mcp dev-debug --config developer.json [--managed-application] [--startup параметр] [--lease-seconds 60] [--hidden]
  1c-mcp dev-init [--personal [--allow-debug]] --target имя --source путь-к-1Cv8.1CD --dir новый-каталог --configuration имя --version версия --scope модуль [--scope модуль] [--designer путь-к-1cv8.exe] [--user имя] [--include-text [--allow-edits [--allow-build] [--allow-database-update]]] [--allow-extensions] [--allow-restore] [--allow-extension-update имя:uuid:sha256] [--suite id:kind[:context]=путь-к-доверенному.exe] [--timeout-seconds 1800]
  1c-mcp dev-approve --config путь-к-developer.json --job job_UUID --sha256 хеш [--suite имя]
  1c-mcp dev-export --config путь-к-developer.json --artifact artifact_UUID --sha256 хеш --out новый-файл
  1c-mcp doctor --developer --config абсолютный-путь-к-developer.json
  1c-mcp serve --stdio --developer --config абсолютный-путь-к-developer.json
  1c-mcp inspect-sources --dump каталог [--object Вид.Имя]
  1c-mcp index-sources --config профиль --base идентификатор --dump каталог --out разрешение.json --object Вид.Имя [--common Имя] [--include-text]
  1c-mcp clients --config абсолютный-путь-к-profile.json --dir каталог [--allow-queries] [--allow-analysis [--export-dir каталог]] [--allow-writes] [--sources разрешение.json]
  1c-mcp serve --stdio --config абсолютный-путь-к-profile.json [--allow-queries] [--allow-analysis [--export-dir каталог]] [--allow-writes] [--sources разрешение.json]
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
	var sources []string
	repeat := func(name string, values *[]string) {
		flags.Func(name, "", func(value string) error {
			if value == "" {
				return bad
			}
			*values = append(*values, value)
			return nil
		})
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprintln(out, usage)
		return nil
	case "version", "--version":
		fmt.Fprintln(out, mcp.Version)
		return nil
	case "dev-export":
		config := flags.String("config", "", "")
		artifact := flags.String("artifact", "", "")
		sha := flags.String("sha256", "", "")
		dst := flags.String("out", "", "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *config == "" || *artifact == "" || *sha == "" || *dst == "" {
			return bad
		}
		if f := developer.ExportArtifact(ctx, *config, *artifact, *sha, *dst); f != nil {
			return f
		}
		fmt.Fprintln(out, *dst)
		return nil
	case "dev-approve":
		config := flags.String("config", "", "")
		job := flags.String("job", "", "")
		sha := flags.String("sha256", "", "")
		suite := flags.String("suite", "", "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *config == "" || *job == "" || *sha == "" {
			return bad
		}
		if f := developer.Approve(ctx, *config, *job, *sha, *suite); f != nil {
			return f
		}
		fmt.Fprintln(out, "Однократное разрешение сохранено для", *job, *sha)
		return nil
	case "dev-pin-parent":
		path := flags.String("config", "", "")
		form := flags.String("form", "", "")
		revoke := flags.Bool("revoke", false, "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *path == "" || *form == "" {
			return bad
		}
		if f := developer.PinParent(*path, *form, *revoke); f != nil {
			return f
		}
		fmt.Fprintln(out, "Обновлено разрешение на проверку наследуемых команд", *form)
		return nil
	case "dev-pin-extension":
		path := flags.String("config", "", "")
		var g developer.ExtensionUpdateGrant
		flags.StringVar(&g.Name, "name", "", "")
		flags.StringVar(&g.UUID, "uuid", "", "")
		flags.StringVar(&g.SourceSHA, "sha256", "", "")
		revoke := flags.Bool("revoke", false, "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *path == "" || g.Name == "" {
			return bad
		}
		if !*revoke && g.UUID == "" && g.SourceSHA == "" {
			actual, f := developer.ExtensionIdentity(ctx, *path, g.Name)
			if f != nil {
				return f
			}
			fmt.Fprintln(out, actual.Name, actual.UUID, actual.SourceSHA)
			return nil
		}
		if f := developer.PinExtension(*path, g, *revoke); f != nil {
			return f
		}
		fmt.Fprintln(out, "Обновлены разрешения расширения", g.Name)
		return nil
	case "dev-pin-suite":
		path := flags.String("config", "", "")
		var s developer.Suite
		flags.StringVar(&s.ID, "id", "", "")
		flags.StringVar(&s.Kind, "kind", "", "")
		flags.StringVar(&s.Context, "context", "", "")
		flags.StringVar(&s.Exe, "exe", "", "")
		flags.StringVar(&s.SHA, "sha256", "", "")
		revoke := flags.Bool("revoke", false, "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *path == "" || s.ID == "" {
			return bad
		}
		if f := developer.PinSuite(ctx, *path, s, *revoke); f != nil {
			return f
		}
		fmt.Fprintln(out, "Обновлены разрешения набора", s.ID)
		return nil
	case "dev-tidy":
		path := flags.String("config", "", "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *path == "" {
			return bad
		}
		n, f := developer.Tidy(ctx, *path)
		fmt.Fprintf(out, "Освобождено %d байт. Именованные точки сохранены.\n", n)
		if f != nil {
			return f
		}
		return nil
	case "dev-recover":
		path := flags.String("config", "", "")
		request := flags.String("request", "", "")
		digest := flags.String("image-sha256", "", "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *path == "" {
			return bad
		}
		if f := developer.Recover(ctx, *path, *request, *digest); f != nil {
			return f
		}
		return nil
	case "dev-debug":
		path := flags.String("config", "", "")
		var opt developer.DebugOptions
		flags.BoolVar(&opt.Managed, "managed-application", false, "")
		flags.BoolVar(&opt.Hidden, "hidden", false, "")
		flags.StringVar(&opt.Startup, "startup", "", "")
		flags.IntVar(&opt.Lease, "lease-seconds", 60, "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *path == "" {
			return bad
		}
		if f := developer.DebugHost(ctx, *path, opt, out); f != nil {
			return f
		}
		return nil
	case "dev-init":
		var opt developer.Options
		flags.BoolVar(&opt.Personal, "personal", false, "")
		flags.BoolVar(&opt.AllowDebug, "allow-debug", false, "")
		flags.StringVar(&opt.Target, "target", "", "")
		flags.StringVar(&opt.Source, "source", "", "")
		flags.StringVar(&opt.Dir, "dir", "", "")
		flags.StringVar(&opt.Configuration, "configuration", "", "")
		flags.StringVar(&opt.Version, "version", "", "")
		flags.StringVar(&opt.User, "user", "", "")
		flags.BoolVar(&opt.IncludeText, "include-text", false, "")
		flags.BoolVar(&opt.AllowEdits, "allow-edits", false, "")
		flags.BoolVar(&opt.AllowBuild, "allow-build", false, "")
		flags.BoolVar(&opt.AllowDatabaseUpdate, "allow-database-update", false, "")
		flags.BoolVar(&opt.AllowExtensions, "allow-extensions", false, "")
		flags.BoolVar(&opt.AllowRestore, "allow-restore", false, "")
		flags.Func("allow-extension-update", "", func(value string) error {
			parts := strings.Split(value, ":")
			if len(parts) != 3 {
				return bad
			}
			opt.AllowExtensionUpdates = true
			opt.ExtensionUpdates = append(opt.ExtensionUpdates, developer.ExtensionUpdateGrant{Name: parts[0], UUID: parts[1], SourceSHA: parts[2]})
			return nil
		})
		flags.Func("suite", "", func(value string) error {
			spec, path, ok := strings.Cut(value, "=")
			if !ok || path == "" {
				return bad
			}
			id, kind, ok := strings.Cut(spec, ":")
			if !ok || kind == "" || id == "" {
				return bad
			}
			kind, contextName, _ := strings.Cut(kind, ":")
			opt.Suites = append(opt.Suites, developer.Suite{ID: id, Kind: kind, Context: contextName, Exe: path})
			return nil
		})
		flags.IntVar(&opt.TimeoutSeconds, "timeout-seconds", 1800, "")
		designer := flags.String("designer", "", "")
		repeat("scope", &opt.Scopes)
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
			return bad
		}
		if f := developer.Init(ctx, opt, *designer); f != nil {
			return f
		}
		fmt.Fprintln(out, filepath.Join(opt.Dir, "developer.json"))
		fmt.Fprintln(out, filepath.Join(opt.Dir, "clients", "codex.toml"))
		return nil
	case "setup":
		persona := flags.String("demo", "", "")
		dir := flags.String("dir", "", "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *persona == "" {
			return bad
		}
		return setup.Create(ctx, out, *persona, *dir, exe)
	case "inspect-sources":
		root := flags.String("dump", "", "")
		object := flags.String("object", "", "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *root == "" {
			return bad
		}
		return source.Inspect(ctx, *root, *object, out)
	case "index-sources":
		config := flags.String("config", "", "")
		var sel source.Selection
		flags.StringVar(&sel.Base, "base", "", "")
		flags.StringVar(&sel.Root, "dump", "", "")
		flags.StringVar(&sel.Out, "out", "", "")
		flags.BoolVar(&sel.IncludeText, "include-text", false, "")
		repeat("object", &sel.Objects)
		repeat("common", &sel.Common)
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *config == "" || len(sel.Objects) == 0 {
			return bad
		}
		p, err := profile.Load(*config)
		if err != nil {
			return err
		}
		if p.Format != profile.LiveFormat {
			return bad
		}
		transport := live.Transport()
		defer transport.CloseIdleConnections()
		reader := &live.Reader{Profile: p, Store: live.NativeStore{}, Transport: transport}
		return source.Prepare(ctx, reader, sel, out)
	case "clients":
		repeat("sources", &sources)
		config := flags.String("config", "", "")
		dir := flags.String("dir", "", "")
		queries := flags.Bool("allow-queries", false, "")
		writes := flags.Bool("allow-writes", false, "")
		reads := flags.Bool("allow-analysis", false, "")
		exportDir := flags.String("export-dir", "", "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *config == "" || *dir == "" {
			return bad
		}
		p, err := profile.Load(*config)
		if err != nil {
			return err
		}
		return setup.WriteConfiguredClients(out, exe, *config, *dir, p.Format == profile.LiveFormat, *queries, *writes, *reads, *exportDir, sources...)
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
		dev := flags.Bool("developer", false, "")
		var stdio, capture, queries, allowQueries, allowWrites, allowAnalysis bool
		var exportDir string
		if args[0] == "serve" {
			repeat("sources", &sources)
			flags.BoolVar(&stdio, "stdio", false, "")
			flags.BoolVar(&allowAnalysis, "allow-analysis", false, "")
			flags.StringVar(&exportDir, "export-dir", "", "")
			flags.BoolVar(&allowWrites, "allow-writes", false, "")
			flags.BoolVar(&allowQueries, "allow-queries", false, "")
			flags.BoolVar(&queries, "capture-demo-queries", false, "")
			flags.BoolVar(&capture, "capture-demo-results", false, "")
		}
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *config == "" || (args[0] == "serve" && !stdio) {
			return bad
		}
		if *dev {
			mixed := false
			flags.Visit(func(f *flag.Flag) {
				switch f.Name {
				case "stdio", "developer", "config":
				default:
					mixed = true
				}
			})
			if mixed {
				return bad
			}
			engine, f := developer.Open(*config)
			if f != nil {
				return f
			}
			defer engine.Close()
			if args[0] == "doctor" {
				fmt.Fprintf(out, "[OK] 1C MCP %s · проверены профиль разработчика и Конфигуратор · инструментов %d\n", mcp.DeveloperVersion, len(engine.Tools()))
				return nil
			}
			server, err := mcp.NewDeveloper(engine)
			if err != nil {
				return err
			}
			err = server.Run(ctx, &sdk.StdioTransport{})
			if release := engine.Shutdown(); release != nil {
				return release
			}
			return err
		}
		p, err := profile.Load(*config)
		if err != nil {
			return err
		}
		if (allowQueries || allowWrites || allowAnalysis || len(sources) > 0) && p.Format != profile.LiveFormat || (exportDir != "" && !allowAnalysis) {
			return bad
		}
		if p.Format == profile.LiveFormat {
			if capture || queries {
				return errors.New("запись деморезультатов запрещена для реальных подключений")
			}
			transport := live.Transport()
			defer transport.CloseIdleConnections()
			reader := &live.Reader{Profile: p, Store: live.NativeStore{}, Transport: transport, AllowQueries: allowQueries, AllowAnalysis: allowAnalysis, AllowWrites: allowWrites}
			service := app.New(p, reader)
			defer service.Close()
			service.EnableSources(sources)
			if exportDir != "" {
				if err := service.EnableExport(exportDir); err != nil {
					return err
				}
			}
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
