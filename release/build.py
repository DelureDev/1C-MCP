"""Build offline-reviewable release archives. No publishing or repository operations."""
import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import subprocess
import sys
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
VERSION = (ROOT / "VERSION").read_text(encoding="ascii").strip()
NAME = f"1c-mcp-v{VERSION}"
STANDARD = "OneCMCP.cfe"
DOCS = ("START.md", "README.md", "RELEASE_NOTES.md", "LICENSE", "CHANGELOG.md", "SECURITY.md", "VERSION",
        "docs/clients.md", "docs/1c.md", "docs/build.md", "docs/example.md", "docs/queries.md",
        "docs/reports.md", "docs/sources.md", "docs/tools.md", "docs/write.md", "docs/developer.md",
        "docs/personal.md", "docs/debugger.md", "docs/roadmap.md",
        "contracts/mcp-developer-v1.json",
        "contracts/mcp-tools-v1.json", "contracts/onec-http-v1.openapi.yaml",
        "onec/iis/default.vrd.template", "onec/New-LocalStand.ps1", "onec/Connect-LocalStand.ps1")
ENV = dict(os.environ, CGO_ENABLED="0", GOOS="windows", GOARCH="amd64", GOENV="off",
           GOWORK="off", GOFLAGS="", GOTOOLCHAIN="local", GOAMD64="v1")
for key in list(ENV):
    if key.startswith("ONECMCP_TEST_"):
        ENV.pop(key)


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def run(args, cwd, capture=False, timeout=300):
    proc = subprocess.run(args, cwd=cwd, env=ENV, check=True, timeout=timeout,
                          stdout=subprocess.PIPE if capture else None)
    if capture:
        return proc.stdout.decode("utf-8").strip()


def snapshot(target):
    # Reviewable allowlist, including every individual source path. Never export Git history or bin/.
    paths = (ROOT / "release/files.txt").read_text(encoding="utf-8").splitlines()
    require(len(paths) == len(set(p.casefold() for p in paths)), "Duplicate paths")
    for value in paths:
        path = PurePosixPath(value)
        require(value and value == path.as_posix() and not path.is_absolute()
                and not (set(path.parts) & {"..", ".git", "dist", "bin", "audit", "evidence"})
                and not re.search(r"[:\\]|(?:^|/)(?:profile|stand)\.json$|\.(?:exe|cfe|cf|epf|erf|bin|1cd|dt|key|pfx|log|env|local\.json)$",
                                  value, re.I), f"Invalid public path: {value}")
        if path.suffix.casefold() == ".xml":
            require(value.startswith("onec/src/") and path.name.casefold() != "configdumpinfo.xml",
                    f"Unexpected configuration file: {value}")
        if path.suffix.casefold() == ".bsl":
            require(value in {"internal/demo/returns.bsl", "onec/src/CommonModules/OneCMCP_Server/Ext/Module.bsl",
                              "onec/src/HTTPServices/OneCMCP_API/Ext/Module.bsl"}, f"Unexpected BSL: {value}")
        src = ROOT / path
        require(src.is_file() and src.resolve() == src, f"Missing file or link: {value}")
        if path.suffix.casefold() == ".json":
            payload = json.loads(src.read_text(encoding="utf-8-sig"))
            require(not isinstance(payload, dict) or payload.get("format") != "onec-sources/v1",
                    f"Local source grant: {value}")
        dst = target / path
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(src, dst)
    check_links(target)
    check_catalog(target)
    for doc in ("README.md", "START.md", "RELEASE_NOTES.md", "CHANGELOG.md"):
        require(f"v{VERSION}" in (target / doc).read_text(encoding="utf-8"), f"Wrong release in {doc}")
    for doc in ("README.md", "START.md", "DEMO.md", "RELEASE_NOTES.md"):
        text = (target / doc).read_text(encoding="utf-8")
        require(r"`bin\1c-mcp.exe`" in text, f"Missing Windows launch path in {doc}")
    notes = (target / "RELEASE_NOTES.md").read_text(encoding="utf-8")
    for asset in (f"{NAME}-source.zip", f"{NAME}-windows-amd64.zip", "SHA256SUMS.txt"):
        require(f"`{asset}`" in notes, f"Missing asset in release notes: {asset}")


def check_catalog(target):
    catalog = json.loads((target / "contracts/mcp-tools-v1.json").read_text(encoding="utf-8"))
    tools = [t["name"] for t in catalog["tools"]]
    guide = (target / "docs/tools.md").read_text(encoding="utf-8")
    documented = re.findall(r"^\| `([a-z][a-z0-9_]*)` \|", guide, re.M)
    require(len(tools) == len(set(tools)) and sorted(documented) == sorted(tools),
            "The public tool guide must document every MCP tool exactly once")
    require(f"Все {len(tools)} инструментов" in guide, "Stale tool count")
    dev = json.loads((target / "contracts/mcp-developer-v1.json").read_text(encoding="utf-8"))
    names = [entry["name"] for entry in dev["tools"]]
    text = (target / "docs/developer.md").read_text(encoding="utf-8")
    listed = re.findall(r"^\| `(dev_[a-z_]+)` \|", text, re.M)
    require(len(names) == len(set(names)) == 30 and sorted(listed) == sorted(names)
            and not set(names).intersection(tools), "Incorrect or mixed developer tool guide")


def check_links(target):
    for md in target.rglob("*.md"):
        for link in re.findall(r"\]\(([^)]+)\)", md.read_text(encoding="utf-8")):
            if link.startswith("https://"):
                continue
            path, _, fragment = link.partition("#")
            resolved = (md.parent / path).resolve() if path else md
            require(resolved.is_relative_to(target) and resolved.is_file(), f"Broken relative link in {md.name}: {link}")
            if fragment:
                # The public docs use plain headings with unique fragment names.
                headers = re.findall(r"^#{1,6} (.+)$", resolved.read_text(encoding="utf-8"), re.M)
                slugs = {re.sub(r"[^\w -]", "", h.lower()).replace(" ", "-") for h in headers}
                require(fragment in slugs, f"Broken heading in {md.name}: {link}")


def notices(source, output):
    # Use the modules actually linked into the executable, including transitives.
    fmt = "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}"
    modules = run(["go", "list", "-mod=readonly", "-deps", "-f", fmt, "./cmd/onec-mcp"], source, True)
    roots = {"Go " + run(["go", "env", "GOVERSION"], source, True):
             Path(run(["go", "env", "GOROOT"], source, True))}
    for item in set(modules.splitlines()):
        if item:
            name, directory = item.split("|", 1)
            roots[name] = Path(directory)
    with output.open("x", encoding="utf-8", newline="\n") as f:
        for name, folder in sorted(roots.items()):
            licenses = sorted(p for p in folder.iterdir() if p.is_file()
                              and p.name.upper().split(".")[0] in {"LICENSE", "COPYING", "NOTICE", "PATENTS"})
            require(any(p.name.upper().startswith(("LICENSE", "COPYING")) for p in licenses),
                    f"Missing license for {name}")
            for path in licenses:
                f.write(f"===== {name} / {path.name} =====\n\n{path.read_text(encoding='utf-8')}\n\n")


def archive(folder, target, prefix):
    with zipfile.ZipFile(target, "x", compression=zipfile.ZIP_DEFLATED) as z:
        for entry in sorted(folder.rglob("*")):
            if entry.is_file():
                name = entry.relative_to(folder).as_posix()
                info = zipfile.ZipInfo(prefix + "/" + name, date_time=(2026, 1, 1, 0, 0, 0))
                info.create_system = 3
                info.external_attr = (0o100755 if entry.suffix == ".exe" else 0o100644) << 16
                z.writestr(info, entry.read_bytes(), compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
    with zipfile.ZipFile(target) as z:
        require(z.testzip() is None, "Damaged ZIP")


def build(dest, demo_only, designer):
    require(os.name == "nt" and sys.version_info >= (3, 11), "Use Windows x64 and Python 3.11+")
    require(re.fullmatch(r"\d+\.\d+\.\d+(?:-[a-z0-9.-]+)?", VERSION), "Invalid version")
    require(not dest.exists(), "Use a fresh output directory")
    dest.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="onec-build-", dir=dest.parent) as temp:
        temp = Path(temp)
        src, bundle, assets = temp / "source", temp / "bundle", temp / "assets"
        assets.mkdir()
        snapshot(src)
        archive(src, assets / f"{NAME}-source.zip", NAME)
        run(["go", "mod", "verify"], src)
        run(["go", "vet", "-mod=readonly", "./..."], src)
        run(["go", "test", "-mod=readonly", "-count=1", "-timeout=90s", "./..."], src)
        exe = bundle / "bin/1c-mcp.exe"
        exe.parent.mkdir(parents=True)
        run(["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", exe, "./cmd/onec-mcp"], src)
        require(run([exe, "version"], src, True) == VERSION, "CLI version mismatch")
        notices(src, bundle / "THIRD_PARTY_NOTICES.txt")
        if demo_only:
            # CI has no proprietary 1C platform. Its demo package makes no CFE claims.
            files = ("LICENSE", "VERSION", "DEMO.md", "docs/clients.md")
        else:
            files = DOCS
            shell = shutil.which("pwsh") or shutil.which("powershell.exe")
            require(shell, "PowerShell required")
            env_script = ("$ErrorActionPreference='Stop'; $p = & './onec/Build-Standard.ps1'"
                          + (" -Designer $env:ONEC_DESIGNER" if designer else "")
                          + "; [IO.File]::WriteAllText((Join-Path $PWD 'artifact.txt'),$p.Path)")
            if designer:
                ENV["ONEC_DESIGNER"] = str(designer.resolve(strict=True))
            run([shell, "-NoProfile", "-NonInteractive", "-Command", env_script], src, timeout=2400)
            artifact = Path((src / "artifact.txt").read_text(encoding="utf-8-sig")).resolve(strict=True)
            require(artifact.name == STANDARD and artifact.is_relative_to(src / "bin/build-1c")
                    and artifact.stat().st_size > 0, "Expected freshly built standard CFE")
            (bundle / "onec").mkdir()
            shutil.copyfile(artifact, bundle / "onec" / STANDARD)
        for name in files:
            dst = bundle / name
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(src / name, dst)
        check_links(bundle)
        payload = {p.relative_to(bundle).as_posix(): digest(p) for p in sorted(bundle.rglob("*")) if p.is_file()}
        manifest = {"version": VERSION, "target": "windows-amd64", "demo_only": demo_only,
                    "go": run(["go", "env", "GOVERSION"], src, True), "sha256": payload}
        (bundle / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8", newline="\n")
        package = NAME + ("-demo" if demo_only else "") + "-windows-amd64"
        zip_path = assets / (package + ".zip")
        archive(bundle, zip_path, package)
        extracted = temp / "Проверка архива"
        with zipfile.ZipFile(zip_path) as z:
            z.extractall(extracted)
        run([sys.executable, "-B", "tests/smoke.py", extracted / package], src, timeout=120)
        sums = "".join(f"{digest(p)}  {p.name}\n" for p in sorted(assets.glob("*.zip")))
        (assets / "SHA256SUMS.txt").write_text(sums, encoding="ascii", newline="\n")
        assets.rename(dest)
        print(sums, end="")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, default=ROOT / "dist" / NAME)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--demo-only", action="store_true", help="For CI without 1C. Excludes extension and IIS files.")
    mode.add_argument("--designer", type=Path, help="1cv8.exe from a trusted local platform installation")
    args = parser.parse_args()
    build(args.out.resolve(), args.demo_only, args.designer)
