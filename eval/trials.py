"""The trials Harbor keeps under eval/jobs: which version ran which task, and what the verifier said."""

from __future__ import annotations

import json
import re
from dataclasses import dataclass, field
from datetime import datetime
from pathlib import Path

JOBS = Path(__file__).resolve().parent / "jobs"


def when(s):
    """A time as Harbor or ollupi wrote it, some with more fractional digits than Python reads."""
    return datetime.fromisoformat(re.sub(r"(\.\d{6})\d+", r"\1", s).replace("Z", "+00:00")) if s else None


def timeout_policy(config):
    """Describe departures from task limits without retaining credentials in the config."""
    changes = []
    for role in ("agent", "verifier"):
        settings = config.get(role) or {}
        seconds = settings.get("override_timeout_sec")
        cap = settings.get("max_timeout_sec")
        multiplier = config.get(role + "_timeout_multiplier")
        if multiplier is None:
            multiplier = config.get("timeout_multiplier", 1)
        if seconds or cap or multiplier != 1:
            limit = f"{seconds:g}s" if seconds else "task"
            if cap:
                limit = f"min({limit},{cap:g}s)"
            if multiplier != 1:
                limit += f"×{multiplier:g}"
            changes.append(f"{role} {limit}")
    return ", ".join(changes)


@dataclass
class Trial:
    path: Path
    task: str
    job: str
    agent: str
    version: str
    model: str
    minutes: float | None
    exception: str | None
    tested: bool
    passed: bool
    cost: "Cost | None"

    sandbox: dict = field(default_factory=dict)
    timeout_policy: str = ""

    @property
    def timeout(self):
        return self.exception == "AgentTimeoutError"

    @classmethod
    def read(cls, path):
        result = path / "result.json"
        r = json.loads(result.read_text()) if result.is_file() else {}
        info = r.get("agent_info") or {}
        run = r.get("agent_execution") or {}
        start, end = when(run.get("started_at")), when(run.get("finished_at"))
        reward = path / "verifier" / "reward.txt"
        manifest = path / "agent/sandbox.json"
        sandbox = json.loads(manifest.read_text()) if manifest.is_file() else {}
        status = sandbox.get("status", "ready")
        tested = status == "ready" and (path / "verifier/ctrf.json").is_file() and reward.is_file()
        return cls(
            path=path,
            sandbox=sandbox,
            timeout_policy=timeout_policy(r.get("config") or {}),
            task=r.get("task_name") or path.name.split("__")[0],
            job=path.parent.name,
            agent=info.get("name", "?"),
            version=sandbox.get("agent_version") or info.get("version") or "?",
            model=(info.get("model_info") or {}).get("name", "?"),
            minutes=(end - start).total_seconds() / 60 if start and end else None,
            exception=(r.get("exception_info") or {}).get("exception_type") if status == "ready" else status,
            tested=tested,
            passed=tested and float(reward.read_text().strip() or 0) >= 1,
            cost=Cost.read(path / "agent" / "ollupi-items.json"),
        )


def tool_output(item):
    result = item.get("result") or {}
    return result.get("Output", result.get("output"))


def command_repeats(calls):
    """Compare successive observations for the same command within one turn."""
    last = {}
    for n, item in enumerate(calls, 1):
        if item.get("tool") != "run_command":
            continue
        out = tool_output(item)
        if not isinstance(out, dict) or "exit_code" not in out:
            continue  # No observation yet, e.g. a background task handle.
        try:
            args = json.loads(item.get("arguments") or "{}")
        except json.JSONDecodeError:
            continue
        if not isinstance(args, dict) or not args:
            continue
        key = (item.get("turn", 0), json.dumps(args, sort_keys=True))
        observed = tuple(out.get(k) for k in ("work_dir", "exit_code", "stdout", "stderr",
                                               "signal", "timed_out_after_sec", "truncated"))
        if key in last:
            previous, before = last[key]
            if observed != before:
                kind = "changed result"
            elif out["exit_code"] != 0:
                kind = "same nonzero result"
            else:
                kind = "same zero result"
            yield n, previous, kind
        last[key] = n, observed


@dataclass
class Cost:
    """What a trial's turns spent: model responses, tool calls and tokens."""

    responses: int
    calls: int
    failed: int
    input: int
    cached: int
    output: int
    read_lines: int
    tree: dict | None = None

    @classmethod
    def read(cls, path):
        if not path.is_file():
            return None
        data = json.loads(path.read_text())
        items, usage = data["items"], data["turn"].get("usage") or {}
        calls = [it for it in items if it["type"] == "toolCall"]
        reads = [tool_output(it) for it in calls if it.get("tool") == "read_file"]
        tree = data.get("tree")
        return cls(
            tree={k: tree[k] for k in ("children", "responses", "calls", "input", "cached", "output", "complete")}
            if tree is not None else None,
            read_lines=sum(r["endLine"] - r["startLine"] + 1 for r in reads if isinstance(r, dict)
                           and 1 <= (r.get("startLine") or 0) <= (r.get("endLine") or 0)),
            responses=len({it["responseId"] for it in items if it.get("responseId")}),
            calls=len(calls),
            failed=sum(it.get("status") != "completed" for it in calls),
            input=usage.get("inputTokens", 0),
            cached=usage.get("cachedInputTokens", 0),
            output=usage.get("outputTokens", 0),
        )


def read_all(jobs=JOBS, job=None):
    """ollupi's trials, in the order their jobs ran."""
    for result in sorted(jobs.glob("*/*/result.json")):
        if job is not None and result.parent.parent.name != job:
            continue
        trial = Trial.read(result.parent)
        if trial.agent == "ollupi":
            yield trial
