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
    failed = []
    for i, test in enumerate(tests, 1):
        if test.get("status") == "failed":
            name = str(test.get("name", "")).partition("[")[0].split("::")[-1]
            failed.append(dict(index=i, name=name if name in known else None))
    report = trial / "verifier/ctrf.json"
    error = str(turn.get("error", ""))
    return dict(
        verifier="present" if tests else ("empty" if report.is_file() else "missing"),
        failed_tests=failed,
        output_recovery_failed=error.startswith("run: output recovery ("),
        requests=requests, outcomes=dict(outcomes),
        retries=sum(max(0, len(r.get("attempts", [])) - 1) for r in requests),
        recoveries=sum(r["recovery"] for r in requests),
        truncated=sum(n for key, n in outcomes.items() if key.startswith("cut_")),
    )
