#!/usr/bin/env python3
"""Unit tests for fbconfig.py (stdlib unittest). Run: python3 -m unittest test_fbconfig -v"""
import json
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "fbconfig.py"


def run(home, *argv, stdin=None):
    return subprocess.run(
        [sys.executable, str(SCRIPT), "--home", str(home), *argv],
        input=stdin, capture_output=True, text=True)


class FBConfig(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.home = Path(self.tmp.name)
        (self.home / "state").mkdir(parents=True)
        self.db = self.home / "state" / "forebrain.state.sqlite"
        con = sqlite3.connect(str(self.db))
        con.executescript("""
        CREATE TABLE fb_config (section TEXT PRIMARY KEY, value_json TEXT NOT NULL,
          updated_at_ms INTEGER NOT NULL) STRICT;
        CREATE TABLE fb_env_vars (name TEXT PRIMARY KEY, value TEXT NOT NULL,
          updated_at_ms INTEGER NOT NULL) STRICT;
        CREATE TABLE fb_session_permission_state (session_id TEXT PRIMARY KEY,
          preset TEXT NOT NULL, source TEXT NOT NULL, updated_at INTEGER NOT NULL) STRICT;
        CREATE TABLE fb_llm_models (id TEXT PRIMARY KEY, provider TEXT NOT NULL,
          model TEXT NOT NULL, base_url TEXT NOT NULL DEFAULT '', api_path TEXT NOT NULL DEFAULT '',
          api_key TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL DEFAULT 0,
          updated_at INTEGER NOT NULL DEFAULT 0) STRICT;
        """)
        con.execute("INSERT INTO fb_config VALUES ('compact','{\"auto_compact_percent\":50}',0)")
        con.execute("INSERT INTO fb_config VALUES ('agents','{\"defaults\":{\"mcp_servers\":[]}}',0)")
        con.execute("INSERT INTO fb_llm_models (id,provider,model,api_key) VALUES ('m1','deepseek','deepseek-chat','sk-secret')")
        con.commit()
        con.close()
        (self.home / "forebrain.yaml").write_text(
            "gateway:\n  http_addr: \"127.0.0.1:6060\"  # loopback\n  auth:\n    token: \"abc123\" # inline comment\n")

    def tearDown(self):
        self.tmp.cleanup()

    def section(self, name):
        con = sqlite3.connect(str(self.db))
        row = con.execute("SELECT value_json FROM fb_config WHERE section=?", (name,)).fetchone()
        con.close()
        return json.loads(row[0]) if row else None

    def test_paths_and_gateway_parse(self):
        r = run(self.home, "paths")
        self.assertEqual(r.returncode, 0, r.stderr)
        out = json.loads(r.stdout)
        self.assertEqual(out["gateway_addr"], "http://127.0.0.1:6060")
        self.assertTrue(out["gateway_token_available"])
        self.assertFalse(out["gateway_reachable"])  # nothing listening
        self.assertNotIn("abc123", r.stdout)

    def test_set_section_backup_and_restore(self):
        r = run(self.home, "set-section", "--section", "compact",
                "--json", '{"auto_compact_percent": 70}')
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.section("compact"), {"auto_compact_percent": 70})
        self.assertIn("restore:", r.stdout)
        backups = list((self.home / "state" / "guide-backups").glob("compact-*.json"))
        self.assertEqual(len(backups), 1)
        r2 = run(self.home, "restore", "--backup", str(backups[0]))
        self.assertEqual(r2.returncode, 0, r2.stderr)
        self.assertEqual(self.section("compact"), {"auto_compact_percent": 50})

    def test_set_section_rejects_unknown_section(self):
        r = run(self.home, "set-section", "--section", "gateway", "--json", "{}")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("not a writable object section", r.stderr)

    def test_approval_preset_is_not_direct_writable(self):
        r = run(self.home, "set-section", "--section", "approval_preset",
                "--json", '"full_access"')
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("scalar", r.stderr)

    def test_set_section_rejects_non_object(self):
        r = run(self.home, "set-section", "--section", "compact", "--json", "[1,2]")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("JSON object", r.stderr)

    def test_setting_scalar(self):
        r = run(self.home, "setting", "--path", "compact.auto_compact_percent", "--value", "80")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.section("compact"), {"auto_compact_percent": 80})

    def test_setting_refuses_crossing_scalar(self):
        run(self.home, "set-section", "--section", "compact",
            "--json", '{"prompt": "hi"}')
        r = run(self.home, "setting", "--path", "compact.prompt.x", "--value", "1")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("non-object", r.stderr)

    def test_dry_run_writes_nothing(self):
        r = run(self.home, "set-section", "--section", "compact",
                "--json", '{"auto_compact_percent": 99}', "--dry-run")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.section("compact"), {"auto_compact_percent": 50})
        self.assertFalse((self.home / "state" / "guide-backups").exists())

    def test_var_set_stdin_and_redaction(self):
        r = run(self.home, "var-set", "BIGMODEL_KEY", "--stdin", stdin="sk-topsecret\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("sk-topsecret", r.stdout)
        con = sqlite3.connect(str(self.db))
        v = con.execute("SELECT value FROM fb_env_vars WHERE name='BIGMODEL_KEY'").fetchone()[0]
        con.close()
        self.assertEqual(v, "sk-topsecret")

    def test_preset_millisecond_stamp(self):
        r = run(self.home, "preset", "--session", "s1", "--preset", "full_access")
        self.assertEqual(r.returncode, 0, r.stderr)
        con = sqlite3.connect(str(self.db))
        row = con.execute("SELECT preset, source, updated_at FROM fb_session_permission_state WHERE session_id='s1'").fetchone()
        con.close()
        self.assertEqual(row[0], "full_access")
        self.assertEqual(row[1], "picker")
        self.assertGreater(row[2], 1_000_000_000_000)  # milliseconds, not seconds
        bad = run(self.home, "preset", "--session", "s1", "--preset", "read_only")
        self.assertNotEqual(bad.returncode, 0)

    def test_get_models_redacts_key(self):
        r = run(self.home, "get", "--models")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("sk-secret", r.stdout)
        self.assertIn("set", r.stdout)

    def test_redacts_hyphenated_credential_headers(self):
        run(self.home, "set-section", "--section", "agents", "--json",
            '{"defaults":{"mcp_servers":[{"name":"s","transport":"streamable_http",'
            '"url":"https://x.invalid/mcp","headers":{"x-api-key":"sk-hyphen",'
            '"api-key":"sk-apikey","Authorization":"Bearer sk-auth"}}]}}')
        r = run(self.home, "get", "--section", "agents")
        self.assertEqual(r.returncode, 0, r.stderr)
        for leak in ("sk-hyphen", "sk-apikey", "sk-auth"):
            self.assertNotIn(leak, r.stdout)

    def test_api_refuses_without_gateway(self):
        r = run(self.home, "api", "--method", "GET", "--path", "/api/settings")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("no gateway reachable", r.stderr)

    def test_restore_rejects_out_of_whitelist_section(self):
        bad = self.home / "bad-backup.json"
        bad.write_text(json.dumps({"kind": "section", "section": "approval_preset",
                                   "value_json": '"full_access"'}))
        r = run(self.home, "restore", "--backup", str(bad))
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("not a writable object section", r.stderr)
        self.assertIsNone(self.section("approval_preset"))

    def test_restore_rejects_invalid_json(self):
        bad = self.home / "bad-backup.json"
        bad.write_text(json.dumps({"kind": "section", "section": "compact",
                                   "value_json": "not json at all"}))
        r = run(self.home, "restore", "--backup", str(bad))
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("not valid JSON", r.stderr)
        self.assertEqual(self.section("compact"), {"auto_compact_percent": 50})

    def test_set_section_bad_json_is_readable(self):
        r = run(self.home, "set-section", "--section", "compact", "--json", "{bad")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("invalid JSON", r.stderr)
        self.assertNotIn("Traceback", r.stderr)

    def test_backup_file_is_0600(self):
        run(self.home, "set-section", "--section", "compact",
            "--json", '{"auto_compact_percent": 70}')
        backups = list((self.home / "state" / "guide-backups").glob("compact-*.json"))
        self.assertEqual(len(backups), 1)
        self.assertEqual(backups[0].stat().st_mode & 0o777, 0o600)

    def test_preset_unknown_session_is_readable(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        home = Path(tmp.name)
        (home / "state").mkdir(parents=True)
        con = sqlite3.connect(str(home / "state" / "forebrain.state.sqlite"))
        con.executescript("""
        CREATE TABLE fb_sessions (id TEXT PRIMARY KEY) STRICT;
        CREATE TABLE fb_session_permission_state (session_id TEXT PRIMARY KEY
          REFERENCES fb_sessions(id) ON DELETE CASCADE, preset TEXT NOT NULL,
          source TEXT NOT NULL, updated_at INTEGER NOT NULL) STRICT;
        """)
        con.commit()
        con.close()
        (home / "forebrain.yaml").write_text("gateway:\n  auth:\n    token: \"t\"\n")
        r = run(home, "preset", "--session", "nosuch", "--preset", "full_access")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("no session", r.stderr)
        self.assertNotIn("Traceback", r.stderr)
        self.assertFalse((home / "state" / "guide-backups").exists())


if __name__ == "__main__":
    unittest.main()
