#!/usr/bin/env python3
import datetime as dt
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time


ROOT = Path(__file__).resolve().parents[2]
REFERENCE = 978307200
FIVE_HOURS = 5 * 3600


def mock_server():
    home = Path(os.environ["CODEX_HOME"])
    case = json.loads((home / "case.json").read_text())
    state = home / "methods"
    submitted = False
    reads = 0
    opened = False

    def send(value):
        print(json.dumps(value), flush=True)

    for line in sys.stdin:
        request = json.loads(line)
        method = request["method"]
        with state.open("a") as log:
            log.write(method + "\n")
        params = request.get("params", {})
        now = int(time.time() + float(os.environ["QUOTA_REFRESH_CLOCK_OFFSET"]))
        if method == "initialize":
            result = {}
        elif method == "initialized":
            continue
        elif method == "accountSession/list":
            assert params == {"refreshWorkspaceMetadata": False}
            result = {"activeSessionId": "fixture", "sessions": [{"sessionId": "fixture",
                      "selectedWorkspaceAccountId": case.get("workspace_after_thread" if opened else "workspace",
                                                            "one")}]}
        elif method == "account/rateLimits/read":
            reads += 1
            reset = case.get("server_active_until", 0)
            used = 11 if reads == 1 and reset > now else 0
            if not used:
                reset = case.get("server_zero_reset", now + FIVE_HOURS)
            if submitted:
                reset = now + FIVE_HOURS + case.get("reset_error", 0)
            result = {
                "accountId": case.get("reported_workspace", "one"),
                "ordinaryUsageAllowed": case.get("allowed", True),
                "rateLimitsByLimitId": {"codex": {"limitId": "codex", "planType": case.get("plan", "plus"),
                    "primary": {"usedPercent": used, "windowDurationMins": 300, "resetsAt": reset},
                    "secondary": {"usedPercent": case.get("weekly_used", 10), "windowDurationMins": 10080,
                                  "resetsAt": now + 400000}}},
            }
        elif method == "config/read":
            assert "--disable" in sys.argv and set(["hooks", "shell_tool", "plugins"]).issubset(sys.argv)
            result = {"config": {"mcp_servers": {"fixture": {"command": "unwanted"}}}}
        elif method == "thread/start":
            assert params["ephemeral"] and params["modelProvider"] == "openai"
            assert params["sandbox"] == "read-only" and params["approvalPolicy"] == "never"
            assert params["serviceTier"] == "default"
            assert params["config"]["mcp_servers"] == {"fixture": {"enabled": False}}
            opened = True
            result = {"thread": {"id": "fixture-thread", "ephemeral": True, "modelProvider": "openai"}}
        elif method == "turn/start":
            assert not submitted and params["threadId"] == "fixture-thread"
            assert params["input"] == [{"type": "text", "text": "Reply only with OK."}]
            cache = json.loads((home / "cache/scheduled-usage.json").read_text())
            assert "lastTriggerAt" in cache
            submitted = True
            if case.get("timeout"):
                time.sleep(25)
                continue
            if not case.get("no_tokens"):
                send({"method": "thread/tokenUsage/updated", "params": {"threadId": "fixture-thread",
                      "turnId": "fixture-turn", "tokenUsage": {"total": {"outputTokens": 1}}}})
            send({"method": "turn/completed", "params": {"threadId": "fixture-thread", "turn": {
                  "id": "fixture-turn", "status": case.get("status", "completed")}}})
            result = {"turn": {"id": "fixture-turn"}}
        else:
            raise AssertionError(method)
        send({"id": request["id"], "result": result})


def verify(stage):
    binary = stage / "QuotaRefresh"
    stub = stage / "mock-codex"
    stub.write_text(f"#!{sys.executable}\n" + Path(__file__).read_text())
    stub.chmod(0o700)
    subprocess.run(["swiftc", "-D", "QUOTA_REFRESH_TEST", "-enable-bare-slash-regex",
                    "macos/Quota.swift", "macos/SessionQuota.swift", "macos/QuotaRefreshCache.swift",
                    "macos/refresh/main.swift", "-o", binary], cwd=ROOT, check=True)
    fixed = dt.datetime.now().astimezone().replace(hour=20, minute=0, second=0, microsecond=0)
    slot = int(fixed.timestamp())

    def run(name, *, local_reset=-200, minute=0, enabled=True, expected_turns=0, expected_reads=1,
            expected_code=0, confirmed=False, repeat=False, parallel=False, previous_trigger=None, **case):
        home = stage / name
        cache = home / "cache"
        cache.mkdir(parents=True)
        if previous_trigger is not None:
            (cache / "scheduled-usage.json").write_text(json.dumps({"account": "one",
                "lastTriggerAt": slot + previous_trigger - REFERENCE}))
        session = home / "sessions" / fixed.strftime("%Y/%m/%d") / "rollout-test.jsonl"
        session.parent.mkdir(parents=True)
        event = {"type": "event_msg", "timestamp": (fixed - dt.timedelta(hours=1)).isoformat(),
                 "payload": {"type": "token_count", "rate_limits": {"limit_id": "codex",
                     "primary": {"window_minutes": 300, "resets_at": slot + local_reset,
                                 "used_percent": case.get("local_used", 2)}}}}
        metadata = {"type": "session_meta", "payload": {"originator": "Codex Desktop",
                     "creator_account_id": "one"}}
        session.write_text(json.dumps(metadata) + "\n" + json.dumps(event) + "\n")
        (home / "case.json").write_text(json.dumps(case))
        env = {**os.environ, "CODEX_HOME": str(home), "QUOTA_REFRESH_MOCK": "1",
               "CODEX_QUOTA_REFRESH_DIR": str(cache),
               "QUOTA_REFRESH_CLOCK_OFFSET": str(slot + minute * 60 - time.time())}
        command = [binary, stub] + (["--start-window"] if enabled else [])
        if parallel:
            processes = [subprocess.Popen(command, env=env) for _ in range(2)]
            for process in processes:
                assert process.wait(timeout=14) == expected_code, name
        else:
            result = subprocess.run(command, env=env, timeout=14, capture_output=True)
            assert result.returncode == expected_code, (name, result.returncode, result.stderr)
        methods = (home / "methods").read_text().splitlines()
        assert methods.count("turn/start") == expected_turns, (name, methods)
        assert methods.count("account/rateLimits/read") == expected_reads, (name, methods)
        data = json.loads((cache / "scheduled-usage.json").read_text())
        if expected_turns:
            assert abs(data["lastTriggerAt"] + REFERENCE - slot) < 12, name
            assert (data["lastUsedFiveHourWindow"]["reset"] + REFERENCE > slot) == confirmed, name
        if repeat:
            assert subprocess.run(command, env=env, timeout=3).returncode == 0, name
            assert (home / "methods").read_text().splitlines() == methods, name
        print(f"PASS {name}", flush=True)

    run("expired", expected_turns=1, expected_reads=2, confirmed=True, repeat=True)
    run("active-local", local_reset=3600)
    run("active-server", server_active_until=slot + 3600)
    run("active-server-zero-percent", server_zero_reset=slot + 3600)
    run("near-expiry", local_reset=1, server_active_until=slot + 1,
        expected_turns=1, expected_reads=3, confirmed=True)
    run("ambiguous", local_used=0)
    run("budget-denied", allowed=False)
    run("budget-unknown", allowed=None)
    run("weekly-exhausted", weekly_used=100)
    run("wrong-plan", plan="pro")
    run("wrong-workspace", workspace="two", expected_code=1, expected_reads=0)
    run("workspace-changed-after-thread", workspace_after_thread="two", expected_code=1)
    run("wrong-response-account", reported_workspace="two", expected_code=1)
    run("late-wake", minute=3)
    run("query-only", enabled=False)
    run("unconfirmed-reset", reset_error=90, expected_turns=1, expected_reads=2)
    run("no-model-output", no_tokens=True, expected_turns=1, expected_reads=2)
    run("failed-turn", status="failed", expected_turns=1, expected_code=1, repeat=True)
    run("timeout", timeout=True, expected_turns=1, expected_code=1, repeat=True)
    run("pending-previous-slot", previous_trigger=-4 * 3600)
    run("concurrent-start", parallel=True, expected_turns=1, expected_reads=2, confirmed=True)


if __name__ == "__main__":
    if os.environ.get("QUOTA_REFRESH_MOCK") == "1":
        mock_server()
    else:
        parent = ROOT / ".tmp/quota-launchd"
        parent.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(prefix="test-trigger-", dir=parent) as temp:
            verify(Path(temp))
