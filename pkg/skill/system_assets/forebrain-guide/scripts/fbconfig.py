#!/usr/bin/env python3
"""Read and change Forebrain Harness's own configuration, for the forebrain-guide skill.

Standard library only. Two write paths:
  * `api` calls the gateway's existing HTTP endpoints (the product validates).
  * `set-section` / `setting` / `var-set` / `preset` read-modify-write the state
    database directly, inside a transaction, backing up the previous value and
    printing a restore command. Direct writes are a fallback for when no gateway
    is reachable; the engine fails the next turn closed if a stored section will
    not validate, so prefer `api`.

Nothing here prints a secret: values under a secret-looking key are shown as
"set". Creating a scheduled task and switching the active primary agent are not
direct writes (the scheduler lives only in the gateway, and a switch rebinds the
runtime); use `api` for them, or give the user the manual path. The approval
preset is a scalar setting, not an object section: change it through the API
(`PUT /api/permissions/approval-default`) or `/permissions`, not `set-section`.

This script speaks SQLite only. An install whose `database.url` points at
MySQL/PostgreSQL must use the gateway API path.
"""
import argparse
import json
import os
import re
import sqlite3
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

# Object-valued runtime sections (fb_config). approval_preset is a scalar
# (ApprovalPresetID string) and is deliberately NOT here: write it via the API.
SECTIONS = {
    "sandbox_workspace_write", "compact", "cron",
    "agents", "hooks", "memories", "batch", "features", "lsp", "peers",
}
PRESETS = {"workspace_write", "full_access"}
SECRET_KEY = re.compile(
    r"(api[-_]?key|token|secret|password|authorization|credential|[_-]key|^key$)",
    re.I)
VAR_REF = re.compile(r"^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$")


def home_dir(args):
    h = args.home or os.environ.get("FOREBRAIN_HOME") or str(Path.home() / ".forebrain")
    return Path(h).expanduser()


def db_path(home):
    return home / "state" / "forebrain.state.sqlite"


def config_path(home):
    for name in ("forebrain.yaml", "forebrain.yml", "forebrain.json"):
        p = home / name
        if p.exists():
            return p
    return home / "forebrain.yaml"


def connect(home):
    p = db_path(home)
    if not p.exists():
        sys.exit(f"no state database at {p}; start forebrain once first, or use the gateway API path")
    con = sqlite3.connect(str(p), isolation_level=None)
    con.execute("PRAGMA busy_timeout=5000")
    con.execute("PRAGMA foreign_keys=ON")
    return con


def redact(obj):
    if isinstance(obj, dict):
        out = {}
        for k, v in obj.items():
            if SECRET_KEY.search(str(k)) and isinstance(v, str) and v:
                out[k] = "set"
            else:
                out[k] = redact(v)
        return out
    if isinstance(obj, list):
        return [redact(x) for x in obj]
    return obj


def dump(obj):
    print(json.dumps(redact(obj), ensure_ascii=False, indent=2, sort_keys=True))


def open_no_proxy(url, req=None, timeout=2):
    # Loopback must not go through HTTP_PROXY: a proxy can make a running local
    # gateway read as unreachable and push the skill to the weaker direct path.
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    return opener.open(req if req is not None else url, timeout=timeout)


def strip_comment(val):
    return re.split(r"\s+#", val, 1)[0].strip()


def read_gateway(home):
    """Return (addr, token_raw) from the config file's gateway block.

    The gateway section lives only in the file (it binds before a database may
    exist). A focused parser reads the two scalars we need; if it cannot, the
    token is reported unavailable and the skill falls back to direct writes.
    """
    p = config_path(home)
    addr, token = "127.0.0.1:6060", ""
    if not p.exists():
        return addr, token
    text = p.read_text(encoding="utf-8")
    if p.suffix == ".json":
        try:
            g = (json.loads(text) or {}).get("gateway", {}) or {}
            addr = g.get("http_addr") or addr
            token = ((g.get("auth") or {}).get("token")) or ""
            return addr, token
        except ValueError:
            return addr, token
    in_gw = in_auth = False
    gw_indent = auth_indent = 0
    for line in text.splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        indent = len(line) - len(line.lstrip())
        stripped = line.strip()
        if indent == 0:
            in_gw = stripped.startswith("gateway:")
            in_auth = False
            gw_indent = indent
            continue
        if not in_gw:
            continue
        if stripped.startswith("auth:") and indent > gw_indent:
            in_auth = True
            auth_indent = indent
            continue
        if in_auth and indent <= auth_indent and not stripped.startswith("token:"):
            in_auth = False
        m = re.match(r"^(http_addr|token)\s*:\s*(.*)$", stripped)
        if not m:
            continue
        key, val = m.group(1), strip_comment(m.group(2))
        if key == "http_addr" and not in_auth:
            addr = val.strip("'\"") or addr
        elif key == "token" and in_auth:
            token = val.strip("'\"")
    return addr, token


def resolve_token(con, raw):
    m = VAR_REF.match(raw or "")
    if m:
        if con is not None:
            try:
                row = con.execute("SELECT value FROM fb_env_vars WHERE name=?",
                                  (m.group(1),)).fetchone()
                if row:
                    return row[0]
            except sqlite3.Error:
                pass
        return os.environ.get(m.group(1), "")
    return raw or ""


def token_for(home, raw):
    """Resolve the gateway token, opening the database only when needed."""
    if VAR_REF.match(raw or "") and db_path(home).exists():
        con = connect(home)
        try:
            return resolve_token(con, raw)
        finally:
            con.close()
    return resolve_token(None, raw)


def gateway_status(home):
    addr, raw = read_gateway(home)
    token = token_for(home, raw)
    base = addr if addr.startswith("http") else "http://" + addr
    reachable = False
    try:
        with open_no_proxy(base + "/healthz", timeout=2) as r:
            reachable = r.status == 200
    except (urllib.error.URLError, OSError, ValueError):
        reachable = False
    return base, reachable, bool(token)


def backup_write(home, payload):
    d = home / "state" / "guide-backups"
    d.mkdir(parents=True, exist_ok=True, mode=0o700)
    stamp = time.strftime("%Y%m%dT%H%M%S")
    name = payload.get("section") or payload.get("table", "row")
    f = d / f"{name}-{stamp}-{int(time.time() * 1000) % 100000}.json"
    # A backup may hold a previous secret: create it 0600 from the start, never
    # briefly world-readable under the umask.
    fd = os.open(str(f), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write(json.dumps(payload, ensure_ascii=False, indent=2))
    return f


def cmd_paths(args):
    home = home_dir(args)
    base, reachable, has_token = gateway_status(home)
    dump({
        "home": str(home),
        "database": str(db_path(home)),
        "config": str(config_path(home)),
        "logs": str(home / "logs"),
        "gateway_addr": base,
        "gateway_reachable": reachable,
        "gateway_token_available": has_token,
    })


def cmd_gateway(args):
    home = home_dir(args)
    base, reachable, has_token = gateway_status(home)
    dump({"addr": base, "reachable": reachable, "token_available": has_token})
    if not reachable:
        print("no gateway reachable: use the direct-write commands, or start one "
              "with `forebrain gateway start`", file=sys.stderr)
    elif not has_token:
        print("gateway reachable but no token in the config file: the API path is "
              "unavailable (a generated token is printed only to the gateway's "
              "stdout); use direct writes or set gateway.auth.token", file=sys.stderr)


def cmd_api(args):
    home = home_dir(args)
    base, reachable, _ = gateway_status(home)
    if not reachable:
        sys.exit("no gateway reachable; use a direct-write command or the manual path")
    _, raw = read_gateway(home)
    token = token_for(home, raw)
    if not token:
        sys.exit("no gateway token available; use a direct-write command or the manual path")
    body = None
    if args.body_file:
        body = Path(args.body_file).read_bytes()
    elif args.body:
        body = args.body.encode("utf-8")
    url = base + args.path
    req = urllib.request.Request(url, data=body, method=args.method.upper())
    req.add_header("Authorization", "Bearer " + token)
    if body is not None:
        req.add_header("Content-Type", "application/json")
    try:
        with open_no_proxy(req, timeout=30) as r:
            data = r.read().decode("utf-8", "replace")
            print(f"HTTP {r.status}")
            try:
                dump(json.loads(data))
            except ValueError:
                print(data)
    except urllib.error.HTTPError as e:
        data = e.read().decode("utf-8", "replace")
        print(f"HTTP {e.code}")
        try:
            dump(json.loads(data))
        except ValueError:
            print(data)
        sys.exit(1)
    except (urllib.error.URLError, OSError) as e:
        sys.exit(f"gateway request failed: {e}")


def get_section(con, section):
    row = con.execute("SELECT value_json FROM fb_config WHERE section=?",
                      (section,)).fetchone()
    return json.loads(row[0]) if row else {}


def write_section(con, home, section, value, dry_run):
    if section not in SECTIONS:
        sys.exit(f"section {section!r} is not a writable object section; allowed: "
                 + ", ".join(sorted(SECTIONS))
                 + ". approval_preset is a scalar: use the API or /permissions")
    if not isinstance(value, dict):
        sys.exit("a config section must be a JSON object")
    new_json = json.dumps(value, ensure_ascii=False, sort_keys=True)
    if dry_run:
        dump({"section": section, "before": get_section(con, section),
              "after": value, "dry_run": True})
        return
    now = int(time.time() * 1000)
    con.execute("BEGIN IMMEDIATE")
    try:
        old = get_section(con, section)
        backup = backup_write(home, {"kind": "section", "section": section,
                                     "value_json": json.dumps(old, ensure_ascii=False)})
        con.execute(
            "INSERT INTO fb_config (section, value_json, updated_at_ms) VALUES (?,?,?) "
            "ON CONFLICT(section) DO UPDATE SET value_json=excluded.value_json, "
            "updated_at_ms=excluded.updated_at_ms",
            (section, new_json, now))
        con.execute("COMMIT")
    except sqlite3.Error:
        con.execute("ROLLBACK")
        raise
    print(f"wrote section {section!r}; applies on the next turn of every surface "
          f"(an MCP server list applies in a new session)")
    print(f"backup: {backup}")
    print(f"restore: python3 {Path(__file__).resolve()} restore --backup {backup}")


def cmd_get(args):
    home = home_dir(args)
    con = connect(home)
    try:
        if args.section:
            dump(get_section(con, args.section))
        elif args.models:
            rows = con.execute(
                "SELECT id, provider, model, base_url, api_path, api_key "
                "FROM fb_llm_models ORDER BY created_at, id").fetchall()
            dump([{"id": r[0], "provider": r[1], "model": r[2], "base_url": r[3],
                   "api_path": r[4], "api_key": "set" if r[5] else ""} for r in rows])
        elif args.vars:
            rows = con.execute("SELECT name FROM fb_env_vars ORDER BY name").fetchall()
            dump([r[0] for r in rows])
        elif args.preset:
            if not args.session:
                sys.exit("--preset needs --session")
            row = con.execute(
                "SELECT preset, source FROM fb_session_permission_state "
                "WHERE session_id=?", (args.session,)).fetchone()
            dump({"session_id": args.session, "preset": row[0] if row else None,
                  "source": row[1] if row else None})
        else:
            sys.exit("get needs --section, --models, --vars or --preset")
    finally:
        con.close()


def cmd_set_section(args):
    home = home_dir(args)
    try:
        if args.json:
            value = json.loads(args.json)
        elif args.file:
            value = json.loads(Path(args.file).read_text(encoding="utf-8"))
        else:
            sys.exit("set-section needs --json or --file")
    except ValueError as e:
        sys.exit(f"invalid JSON: {e}")
    con = connect(home)
    try:
        write_section(con, home, args.section, value, args.dry_run)
    finally:
        con.close()


def cmd_setting(args):
    home = home_dir(args)
    parts = args.path.split(".")
    section = parts[0]
    try:
        value = json.loads(args.value)
    except ValueError as e:
        sys.exit(f"invalid JSON value: {e}")
    con = connect(home)
    try:
        cur = get_section(con, section)
        if len(parts) == 1:
            cur = value
        else:
            node = cur
            for p in parts[1:-1]:
                nxt = node.get(p)
                if nxt is None:
                    nxt = {}
                    node[p] = nxt
                if not isinstance(nxt, dict):
                    sys.exit(f"path {args.path!r} crosses a non-object value at {p!r}")
                node = nxt
            node[parts[-1]] = value
        write_section(con, home, section, cur, args.dry_run)
    finally:
        con.close()


def cmd_var_set(args):
    home = home_dir(args)
    val = sys.stdin.read().rstrip("\n") if args.stdin else args.value
    if val is None:
        sys.exit("var-set needs --value or --stdin")
    con = connect(home)
    try:
        now = int(time.time() * 1000)
        con.execute("BEGIN IMMEDIATE")
        try:
            old = con.execute("SELECT value FROM fb_env_vars WHERE name=?",
                              (args.name,)).fetchone()
            backup = backup_write(home, {"kind": "row", "table": "fb_env_vars",
                                         "key": args.name,
                                         "row": {"name": args.name,
                                                 "value": old[0] if old else None}})
            con.execute(
                "INSERT INTO fb_env_vars (name, value, updated_at_ms) VALUES (?,?,?) "
                "ON CONFLICT(name) DO UPDATE SET value=excluded.value, "
                "updated_at_ms=excluded.updated_at_ms", (args.name, val, now))
            con.execute("COMMIT")
        except sqlite3.Error:
            con.execute("ROLLBACK")
            raise
        print(f"set variable {args.name!r} (value hidden); resolves on the next turn")
        print(f"backup: {backup}")
        print(f"restore: python3 {Path(__file__).resolve()} restore --backup {backup}")
    finally:
        con.close()


def cmd_preset(args):
    home = home_dir(args)
    if args.preset not in PRESETS:
        sys.exit("preset must be workspace_write or full_access")
    con = connect(home)
    try:
        now = int(time.time() * 1000)
        con.execute("BEGIN IMMEDIATE")
        try:
            old = con.execute(
                "SELECT preset, source FROM fb_session_permission_state WHERE session_id=?",
                (args.session,)).fetchone()
            con.execute(
                "INSERT INTO fb_session_permission_state (session_id, preset, source, updated_at) "
                "VALUES (?,?,?,?) ON CONFLICT(session_id) DO UPDATE SET preset=excluded.preset, "
                "source=excluded.source, updated_at=excluded.updated_at",
                (args.session, args.preset, "picker", now))
        except sqlite3.IntegrityError:
            con.execute("ROLLBACK")
            sys.exit(f"no session {args.session!r} in this state database "
                     "(the preset row references fb_sessions); nothing was written")
        except sqlite3.Error:
            con.execute("ROLLBACK")
            raise
        backup = backup_write(home, {"kind": "row", "table": "fb_session_permission_state",
                                     "key": args.session,
                                     "row": {"session_id": args.session,
                                             "preset": old[0] if old else None,
                                             "source": old[1] if old else None}})
        con.execute("COMMIT")
        print(f"session {args.session} preset={args.preset}; applies on its next turn")
        print(f"backup: {backup}")
        print(f"restore: python3 {Path(__file__).resolve()} restore --backup {backup}")
    finally:
        con.close()


def cmd_restore(args):
    home = home_dir(args)
    try:
        payload = json.loads(Path(args.backup).read_text(encoding="utf-8"))
    except (OSError, ValueError) as e:
        sys.exit(f"cannot read backup {args.backup}: {e}")
    # A restore is a direct write too: hold it to the same whitelist and JSON
    # checks, so a crafted or corrupt backup cannot store a section the engine
    # will fail closed on.
    kind = payload.get("kind")
    if kind == "section":
        if payload.get("section") not in SECTIONS:
            sys.exit(f"backup section {payload.get('section')!r} is not a writable object section")
        try:
            obj = json.loads(payload["value_json"])
        except (KeyError, ValueError):
            sys.exit("backup value_json is not valid JSON")
        if not isinstance(obj, dict):
            sys.exit("backup section value must be a JSON object")
    elif kind == "row":
        if payload.get("table") not in ("fb_env_vars", "fb_session_permission_state"):
            sys.exit(f"cannot restore table {payload.get('table')!r}")
    else:
        sys.exit(f"unknown backup kind {kind!r}")
    con = connect(home)
    try:
        con.execute("BEGIN IMMEDIATE")
        try:
            if payload["kind"] == "section":
                now = int(time.time() * 1000)
                con.execute(
                    "INSERT INTO fb_config (section, value_json, updated_at_ms) VALUES (?,?,?) "
                    "ON CONFLICT(section) DO UPDATE SET value_json=excluded.value_json, "
                    "updated_at_ms=excluded.updated_at_ms",
                    (payload["section"], payload["value_json"], now))
            elif payload["kind"] == "row":
                row = payload["row"]
                if payload["table"] == "fb_env_vars":
                    if row.get("value") is None:
                        con.execute("DELETE FROM fb_env_vars WHERE name=?", (payload["key"],))
                    else:
                        con.execute(
                            "INSERT INTO fb_env_vars (name, value, updated_at_ms) VALUES (?,?,?) "
                            "ON CONFLICT(name) DO UPDATE SET value=excluded.value, "
                            "updated_at_ms=excluded.updated_at_ms",
                            (row["name"], row["value"], int(time.time() * 1000)))
                elif payload["table"] == "fb_session_permission_state":
                    if row.get("preset") is None:
                        con.execute("DELETE FROM fb_session_permission_state WHERE session_id=?",
                                    (payload["key"],))
                    else:
                        con.execute(
                            "INSERT INTO fb_session_permission_state "
                            "(session_id, preset, source, updated_at) VALUES (?,?,?,?) "
                            "ON CONFLICT(session_id) DO UPDATE SET preset=excluded.preset, "
                            "source=excluded.source, updated_at=excluded.updated_at",
                            (row["session_id"], row["preset"], row["source"], int(time.time() * 1000)))
                else:
                    sys.exit(f"cannot restore table {payload['table']!r}")
            else:
                sys.exit(f"unknown backup kind {payload['kind']!r}")
            con.execute("COMMIT")
        except sqlite3.Error:
            con.execute("ROLLBACK")
            raise
        print(f"restored from {args.backup}")
    finally:
        con.close()


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--home", help="data root (default FOREBRAIN_HOME or ~/.forebrain)")
    sub = ap.add_subparsers(dest="cmd", required=True)

    sub.add_parser("paths").set_defaults(fn=cmd_paths)
    sub.add_parser("gateway").set_defaults(fn=cmd_gateway)

    a = sub.add_parser("api")
    a.add_argument("--method", required=True)
    a.add_argument("--path", required=True)
    a.add_argument("--body")
    a.add_argument("--body-file")
    a.set_defaults(fn=cmd_api)

    g = sub.add_parser("get")
    g.add_argument("--section")
    g.add_argument("--models", action="store_true")
    g.add_argument("--vars", action="store_true")
    g.add_argument("--preset", action="store_true")
    g.add_argument("--session")
    g.set_defaults(fn=cmd_get)

    s = sub.add_parser("set-section")
    s.add_argument("--section", required=True)
    s.add_argument("--json")
    s.add_argument("--file")
    s.add_argument("--dry-run", action="store_true")
    s.set_defaults(fn=cmd_set_section)

    t = sub.add_parser("setting")
    t.add_argument("--path", required=True, help="dotted path, e.g. compact.auto_compact_percent")
    t.add_argument("--value", required=True, help="JSON value")
    t.add_argument("--dry-run", action="store_true")
    t.set_defaults(fn=cmd_setting)

    v = sub.add_parser("var-set")
    v.add_argument("name")
    v.add_argument("--value")
    v.add_argument("--stdin", action="store_true")
    v.set_defaults(fn=cmd_var_set)

    p = sub.add_parser("preset")
    p.add_argument("--session", required=True)
    p.add_argument("--preset", required=True)
    p.set_defaults(fn=cmd_preset)

    r = sub.add_parser("restore")
    r.add_argument("--backup", required=True)
    r.set_defaults(fn=cmd_restore)

    args = ap.parse_args()
    args.fn(args)


if __name__ == "__main__":
    main()
