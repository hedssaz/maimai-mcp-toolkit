#!/usr/bin/env python3
"""Compare a built Go MCP binary against the published protocol contract."""
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from threading import Thread
from urllib.parse import parse_qs, urlparse

ROOT = Path(__file__).resolve().parents[2]
FRAGMENTS = ("catalog", "identity", "oauth", "rankings", "render", "score_query", "scores")


class WaterFishFixture(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def send_json(self, code, obj):
        payload = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", len(payload))
        self.end_headers()
        self.wfile.write(payload)

    def do_POST(self):
        if self.path == "/api/maimaidxprober/query/player":
            if self.headers.get("Authorization") or self.headers.get("Developer-Token"):
                return self.send_json(500, {"error": "public query sent credentials"})
            return self.send_json(200, {"nickname": "Fixture", "rating": 120, "charts": {
                "sd": [{"song_id": 8, "type": "SD", "level_index": 0, "achievements": 100, "ra": 108}], "dx": [],
            }})
        if self.path == "/oauth/token":
            fields = parse_qs(self.rfile.read(int(self.headers["Content-Length"])).decode())
            expected = "ref:" + hashlib.sha256(b"fixture-app:10001").hexdigest()
            if fields.get("subject") != [expected]:
                return self.send_json(403, {"error": "consent_required"})
            if fields.get("scope") != ["prober.records.read"]:
                return self.send_json(400, {"error": "invalid_scope"})
            return self.send_json(200, {
                "access_token": "fixture-access-only", "token_type": "Bearer", "expires_in": 300,
            })
        return self.send_json(404, {})

    def do_GET(self):
        path = urlparse(self.path)
        if path.path != "/api/maimaidxprober/player/records":
            return self.send_json(404, {})
        if (self.headers.get("Authorization") != "Bearer fixture-access-only"
                or self.headers.get("Developer-Token")
                or "qq" in parse_qs(path.query) or "username" in parse_qs(path.query)):
            return self.send_json(403, {})
        return self.send_json(200, {"records": [{
            "song_id": 8, "type": "SD", "level_index": 0, "achievements": 100, "ra": 108,
        }]})

def verify(binary):
    expected = []
    for fragment in FRAGMENTS:
        path = ROOT / "contracts/public" / f"{fragment}.json"
        payload = path.read_bytes()
        assert payload == (ROOT / "go/cmd/maimai-public/frozen" / path.name).read_bytes(), path
        expected.extend(json.loads(payload)["tools"])
    with ThreadingHTTPServer(("127.0.0.1", 0), WaterFishFixture) as http, tempfile.TemporaryDirectory(
        prefix="maimai-go-stdio-"
    ) as temp:
        Thread(target=http.serve_forever, daemon=True).start()
        base = f"http://127.0.0.1:{http.server_port}"
        env = {
            "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
            "HOME": temp,
            "MAIMAI_DATA_DIR": str(ROOT / "data"),
            "MAIMAI_GO_STATE_DIR": str(Path(temp) / "state"),
            "MAIMAIDX_RENDER_OUTPUT_DIR": str(Path(temp) / "images"),
            "MAIMAIDX_STATIC_DIR": str(ROOT / "maimaidx_render_mcp/static"),
            "NAPCAT_BASE_URL": "http://127.0.0.1:9/",
            "DIVING_FISH_API_BASE_URL": base + "/api/",
            "DIVING_FISH_OAUTH_TOKEN_URL": base + "/oauth/token",
            "DIVING_FISH_CLIENT_ID": "fixture-app",
            "DIVING_FISH_CLIENT_SECRET": "fixture-only",
        }
        p = subprocess.Popen(
            [str(binary)], cwd=ROOT, env=env,
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
        )
        try:
            def send(method, params=None, ident=None):
                req = {"jsonrpc": "2.0", "method": method, "params": params or {}}
                if ident is not None:
                    req["id"] = ident
                p.stdin.write(json.dumps(req) + "\n")
                p.stdin.flush()
                if ident is not None:
                    line = p.stdout.readline()
                    assert line, f"server closed stdout for {method}"
                    res = json.loads(line)
                    assert res["id"] == ident, res
                    return res

            hello = send("initialize", {
                "protocolVersion": "2025-06-18",
                "clientInfo": {"name": "go-stdio-test", "version": "1"},
                "capabilities": {},
            }, 1)
            assert hello["result"]["serverInfo"]["name"] == "maimai-public", hello
            send("notifications/initialized")
            actual = send("tools/list", ident=2)["result"]["tools"]
            assert len(actual) == len(expected) == 60, len(actual)
            for got, want in zip(actual, expected):
                for key in ("name", "description", "inputSchema"):
                    assert got[key] == want[key], (want["name"], key)

            probes = [
                ("search_maimai_songs", {"id": 383, "limit": 1, "format": "json"}),
                ("score_counts", {"counts": {"tap": {"critical": 1}}}),
                ("maimai_lxns_status", {"qq": "10001"}),
                ("qq_identity_cache_status", {}),
                ("developer_token_status", {}),
                ("group_b50_cache_status", {"groupId": "12345"}),
                ("group_song_score_job_status", {"groupId": "12345"}),
                ("render_maimai_music_info", {"music_id": "383", "songType": "standard"}),
            ]
            for ident, (name, params) in enumerate(probes, 3):
                res = send("tools/call", {"name": name, "arguments": params}, ident)
                assert "error" not in res and not res["result"].get("isError"), (name, res)
                if name == "render_maimai_music_info":
                    assert any(x.get("type") == "image" or ".png" in x.get("text", "")
                               for x in res["result"]["content"]), res
            assert send("tools/call", {"name": "not_a_tool"}, 33)["error"]["code"] == -32602
            closed = send("tools/call", {"name": "query_b50", "arguments": {}}, 34)
            assert "error" in closed or closed["result"].get("isError"), closed
            public = send("tools/call", {"name": "query_b50", "arguments": {"qq": "10001"}}, 35)
            assert public["result"]["structuredContent"]["player"]["rating"] == 120, public
            records = send("tools/call", {
                "name": "query_maimai_player_records", "arguments": {"qq": "10001", "musicId": 8},
            }, 36)
            assert len(records["result"]["structuredContent"]["records"]) == 1, records
            assert "fixture-access-only" not in json.dumps(records)
            denied = send("tools/call", {
                "name": "query_maimai_player_records", "arguments": {"qq": "10002"},
            }, 37)
            assert denied["result"]["isError"], denied
            assert denied["result"]["structuredContent"]["error"]["code"] == "AUTH_REQUIRED", denied
            p.stdin.close()
            assert p.wait(timeout=5) == 0
        finally:
            http.shutdown()
            if p.poll() is None:
                p.kill()
                p.wait()

    print("60 项工具定义逐字段一致；11 项业务 smoke（含模拟水鱼 OAuth）、协议错误和 EOF 退出已验证。")


if __name__ == "__main__":
    verify(Path(sys.argv[1]).resolve())
