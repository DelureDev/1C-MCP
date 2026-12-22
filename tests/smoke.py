"""Verify the extracted Windows bundle without an SDK, account, LLM or real 1C database."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import tomllib

ROOT = Path(__file__).resolve().parents[1]
VERSION = (ROOT / "VERSION").read_text(encoding="ascii").strip()


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def read(path):
    return json.loads(path.read_text(encoding="utf-8"))


def exercise(exe, temp):
    profile = temp / "демо профиль"
    cfg = profile / "profile.json"
    for _ in range(2):
        subprocess.run([exe, "setup", "--demo", "analyst", "--dir", profile], check=True, timeout=15)
    subprocess.run([exe, "doctor", "--config", cfg], check=True, timeout=15)
    snippets = profile / "clients"
    agent = read(snippets / "agentport.json")
    require(len(agent["permissions"]) == 22 and set(agent["permissions"].values()) == {"ask"}, "Unexpected policy")
    server = agent["mcpServers"]["onec"]
    require(server == {"command": str(exe), "args": ["serve", "--stdio", "--config", str(cfg)]}, "Wrong paths")
    for name in ("claude-desktop.json", "cursor.json"):
        require(read(snippets / name) == {"mcpServers": {"onec": server}}, "JSON mismatch")
    with (snippets / "codex.toml").open("rb") as f:
        require(tomllib.load(f) == {"mcp_servers": {"onec": server}}, "TOML mismatch")
    with subprocess.Popen([server["command"], *server["args"]], cwd=temp,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        ticket = 0

        def rpc(method, params, notify=False):
            nonlocal ticket
            ticket += 1
            packet = {"jsonrpc": "2.0", "method": method, "params": params}
            if not notify:
                packet["id"] = ticket
            child.stdin.write(json.dumps(packet, ensure_ascii=False).encode() + b"\n")
            child.stdin.flush()
            if not notify:
                reply = json.loads(child.stdout.readline())
                require(reply.get("id") == ticket and "error" not in reply, "RPC failed")
                return reply["result"]

        def call(name, args):
            reply = rpc("tools/call", {"name": name, "arguments": args})
            result = reply["structuredContent"]
            require(result["ok"] and result == json.loads(reply["content"][0]["text"]), "Bad MCP response")
            return result["data"]

        hello = rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                                   "clientInfo": {"name": "release-smoke", "version": "1"}})
        require(hello["serverInfo"]["name"] == "1c-mcp" and hello["serverInfo"]["title"] == "1C MCP",
                "Unexpected MCP name")
        require(hello["serverInfo"]["version"] == VERSION, "MCP version mismatch")
        rpc("notifications/initialized", {}, notify=True)
        require({"onec." + t["name"] for t in rpc("tools/list", {})["tools"]} == set(agent["permissions"]),
                "Catalog drift")
        require({b["base_id"] for b in call("list_bases", {})["bases"]} == {"demo_ut", "demo_bp"}, "Wrong bases")
        # Developer demo uses a synthetic module. Never need a local 1C dump.
        page = dict(base_id="demo_ut", cursor="", limit=10)
        hit, = call("search_code", dict(page, text="ОтразитьВозврат"))["items"]
        procedure = call("get_procedure", dict(page, module_id=hit["module_id"], procedure="ОтразитьВозврат"))
        fragment = call("get_module", dict(base_id="demo_ut", module_id=hit["module_id"],
                                           start_line=hit["line"], line_count=4))
        require(len(procedure["items"]) == 4 and procedure["items"] == fragment["items"]
                and procedure["items"][0] == hit and not procedure["next_cursor"]
                and fragment["items"][2]["line"] == 4
                and "-Строка.Упаковок * Строка.Коэффициент" in fragment["items"][2]["text"],
                "Synthetic source navigation mismatch")
        for base, document, item in [("demo_ut", "Документ.РасходнаяНакладная", "Номенклатура"),
                                     ("demo_bp", "Документ.ПередачаПокупателю", "Позиция")]:
            sample = call("get_sample_data", dict(base_id=base, object=document, fields=["Ссылка"], max_rows=1))
            owner = sample["rows"][0][0]
            args = dict(base_id=base, reference=owner, section="Товары", fields=["Ссылка", item], max_rows=1)
            for after in (0, 1):
                page = call("get_table_part", dict(args, after_line=after))
                line, ref, product = page["rows"][0]
                require(line["value"] == str(after+1) and ref == owner and product["type"] == "reference"
                        and page["truncated"] == (after == 0), "Wrong table part page")
        examples = read(ROOT / "internal/mcp/testdata/1v-queries.json")
        for args in examples:
            require(call("validate_query", args)["valid"], "Demo query rejected")
            result = call("execute_query", args)
            first = [cell["value"] for cell in result["rows"][0]]
            expected = {"demo_ut": ["Чайник", "98"], "demo_bp": ["Фонарь", "82"]}[args["base_id"]]
            require(first == expected and result["row_count"] == 5 and not result["truncated"], "Wrong demo ranking")
        child.stdin.close()
        require(child.wait(timeout=10) == 0, "Process failed to stop")
    print("PASS archive startup, four client snippets, MCP handshake, 22 tools, BSL, rows and rankings in both demos")


def check(folder):
    folder = folder.resolve(strict=True)
    metadata = read(folder / "manifest.json")
    files = {p.relative_to(folder).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest()
             for p in folder.rglob("*") if p.is_file() and p != folder / "manifest.json"}
    require(metadata["version"] == VERSION and files == metadata["sha256"], "Unexpected bundle contents")
    require(not any("local.cfe" in p.lower() or p.endswith(("profile.json", ".1CD", ".log")) for p in files),
            "Private files")
    require({p for p in files if p.lower().endswith(".cfe")} ==
            (set() if metadata["demo_only"] else {"onec/OneCMCP.cfe"}), "Unexpected extension")
    require({"LICENSE", "THIRD_PARTY_NOTICES.txt", "bin/1c-mcp.exe"} <= set(files), "Incomplete bundle")
    require(("DEMO.md" if metadata["demo_only"] else "START.md") in files, "Missing quick start")
    if not metadata["demo_only"]:
        require({"README.md", "RELEASE_NOTES.md", "docs/tools.md", "docs/sources.md", "docs/write.md",
                 "docs/reports.md", "contracts/mcp-tools-v1.json", "contracts/onec-http-v1.openapi.yaml"}
                <= set(files), "Incomplete release documentation")
    exe = folder / "bin/1c-mcp.exe"
    require(subprocess.check_output([exe, "version"], text=True).strip() == VERSION, "Wrong release version")
    with tempfile.TemporaryDirectory(prefix="1C MCP тест ") as scratch:
        temp = Path(scratch)
        env = dict(os.environ, APPDATA=str(temp), XDG_CONFIG_HOME=str(temp), HOME=str(temp))
        subprocess.run([exe], env=env, cwd=temp, input=b"2\n\n", check=True, timeout=15)
        wizard = read(temp / "OneCMCP/demo/accountant/profile.json")
        require([b["base_id"] for b in wizard["bases"]] == ["demo_bp"], "Wrong accountant access")
        exercise(exe, temp)


if __name__ == "__main__":
    check(Path(sys.argv[1]))
