#!/usr/bin/env python3
"""Compare a built Go MCP binary against the published protocol contract."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]
FRAGMENTS = ("catalog", "identity", "oauth", "rankings", "render", "score_query", "scores")


def verify(binary):
    expected = []
    for fragment in FRAGMENTS:
        path = ROOT / "contracts/public" / f"{fragment}.json"
        payload = path.read_bytes()
        assert payload == (ROOT / "go/cmd/maimai-public/frozen" / path.name).read_bytes(), path
        expected.extend(json.loads(payload)["tools"])
    with tempfile.TemporaryDirectory(prefix="maimai-go-stdio-") as temp:
        env = {
            "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
            "HOME": temp,
            "MAIMAI_DATA_DIR": str(ROOT / "data"),
            "MAIMAI_GO_STATE_DIR": str(Path(temp) / "state"),
            "MAIMAIDX_RENDER_OUTPUT_DIR": str(Path(temp) / "images"),
            "MAIMAIDX_STATIC_DIR": str(ROOT / "maimaidx_render_mcp/static"),
            "NAPCAT_BASE_URL": "http://127.0.0.1:9/",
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
            p.stdin.close()
            assert p.wait(timeout=5) == 0
        finally:
            if p.poll() is None:
                p.kill()
                p.wait()

    print("60 项工具定义逐字段一致；8 项业务 smoke 与协议错误、EOF 退出已验证。")


if __name__ == "__main__":
    verify(Path(sys.argv[1]).resolve())
