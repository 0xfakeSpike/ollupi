"""Allowlist evaluation diagnostics before publishing public workflow artifacts."""
import json
import re
from collections import Counter

OUTCOMES = {
    "started", "idle", "cancelled", "deadline", "quota", "rate_limit",
    "payment_required", "http_error", "request_error", "cut_tools", "cut_text",
    "cut_reasoning", "cut_empty", "empty", "stop", "tool_calls", "content_filter", "other",
}
COUNTERS = (
    "id", "start_ms", "duration_ms", "first_chunk_ms", "max_tokens", "thinking_budget",
    "estimated_input", "input_tokens", "cached_tokens", "output_tokens", "reasoning_tokens", "tool_calls",
)


def model_requests(path):
    # Task containers can modify their log files. Never forward arbitrary fields.
    records = {}
    if not path.is_file():
        return []
    with path.open("rb") as f:
        for line in f:
            try:
                row = json.loads(line)
            except (ValueError, RecursionError):
                continue  # Harbor may have stopped the agent during a write.
            if not isinstance(row, dict) or type(row.get("id")) is not int:
                continue
            data = {k: row[k] for k in COUNTERS if type(row.get(k)) is int and 0 <= row[k] < 2**63}
            if "id" not in data:
                continue
            outcome = row.get("outcome")
            data["outcome"] = outcome if isinstance(outcome, str) and outcome in OUTCOMES else "other"
            data["recovery"] = row.get("recovery") is True
            attempts = row.get("attempts")
            if isinstance(attempts, list):
                data["attempts"] = [s for s in attempts if type(s) is int and (s == 0 or 100 <= s <= 599)]
            records[data["id"]] = data
    return [records[i] for i in sorted(records)]


def diagnostics(trial, turn, tests, source):
    requests = model_requests(trial / "agent/ollupi-requests.jsonl")
    outcomes = Counter(r["outcome"] for r in requests)
    # Only publish function names found in the pinned host-side test sources.
    # Test parameters and assertion messages may contain task output.
    known = set()
    for path in (source / "tests").glob("test*.py"):
        known.update(re.findall(r"^\s*def (test_[A-Za-z0-9_]+)\(", path.read_text(errors="replace"), re.M))
    # RewardKit criteria need not have pytest's test_ prefix.
    checks = source / "tests/checks.py"
    if checks.is_file():
        known.update(re.findall(r"^@criterion\s*\n(?:@\w+\n)*def (\w+)\(", checks.read_text(errors="replace"), re.M))
    failed = []
    for i, test in enumerate(tests, 1):
        if test.get("status") == "failed":
            name = str(test.get("name", "")).partition("[")[0].split("::")[-1]
            failed.append(dict(index=i, name=name if name in known else None))
    report = trial / "verifier/ctrf.json"
    error = str(turn.get("error", ""))
    data = dict(
        verifier="present" if tests else ("empty" if report.is_file() else "missing"),
        failed_tests=failed,
        output_recovery_failed=error.startswith("run: output recovery ("),
        requests=requests, outcomes=dict(outcomes),
        retries=sum(max(0, len(r.get("attempts", [])) - 1) for r in requests),
        recoveries=sum(r["recovery"] for r in requests),
        truncated=sum(n for key, n in outcomes.items() if key.startswith("cut_")),
    )

    # Some verifiers expose only a single wrapper test in CTRF. Keep counts
    # and iteration numbers, never trace IDs, free text or submitted data.
    traces = trial / "verifier/trace_summary.json"
    if traces.is_file():
        try:
            summary = json.loads(traces.read_bytes())
        except (ValueError, RecursionError):
            summary = None
        if isinstance(summary, dict):
            passed, total = summary.get("passed_traces"), summary.get("total_traces")
            if type(passed) is int and type(total) is int and 0 <= passed <= total < 2**31:
                data["traces"] = dict(passed=passed, total=total)
    rounds = [int(p.stem[5:]) for p in report.parent.glob("ctrf_*.json")
              if re.fullmatch(r"ctrf_[0-9]{1,5}", p.stem)]
    if rounds:
        data["last_verifier_round"] = max(rounds)
    return data
