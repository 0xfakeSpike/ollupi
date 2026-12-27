"""Run one pinned Terminal-Bench 2.1 trial per disposable GitHub Actions VM."""

import argparse
import json
import os
import re
import secrets
import subprocess
import tomllib
import urllib.request
from contextlib import contextmanager, nullcontext
from pathlib import Path

from request_metrics import diagnostics
from trials import when

HERE = Path(__file__).resolve().parent
BUILD = HERE / "build"
TASKS = (HERE / "tb21-tasks.txt").read_text().splitlines()
MODES = ("oracle", "ollupi")


def select(value):
    names = TASKS if value.strip() == "all" else [s.strip() for s in value.split(",")]
    if not all(n in TASKS for n in names) or len(set(names)) != len(names):
        raise ValueError("Use all or distinct comma-separated names from eval/tb21-tasks.txt")
    return names


def read(path):
    return json.loads(path.read_text()) if path.is_file() else {}


def elapsed(start, end):
    if start and end:
        return round((when(end) - when(start)).total_seconds(), 2)


def events(items, start):
    # Never publish prompts, messages, shell arguments, file paths or tool output.
    for item in items:
        if item.get("type") not in ("toolCall", "agentReport"):
            continue
        name = item.get("tool") or "agentReport"
        output = (item.get("result") or {}).get("Output")
        code = output.get("exit_code") if isinstance(output, dict) else None
        status = item.get("status")
        yield dict(tool=name if re.fullmatch(r"[a-zA-Z0-9_-]{1,64}", name) else "other",
                   start_s=elapsed(start, item.get("startedAt")),
                   duration_s=elapsed(item.get("startedAt"), item.get("completedAt")),
                   status=status if status in ("completed", "failed", "inProgress", "cancelled") else "other",
                   exit_code=code if type(code) is int else None)


def summarize(trial, task, mode, *, source=None):
    result = read(trial / "result.json")
    run = result.get("agent_execution") or {}
    sandbox = read(trial / "agent/sandbox.json")
    tests = read(trial / "verifier/ctrf.json").get("results", {}).get("tests", [])
    reward = ((result.get("verifier_result") or {}).get("rewards") or {}).get("reward")
    exc = (result.get("exception_info") or {}).get("exception_type")
    valid = (mode == "oracle" or sandbox.get("status") == "ready") and tests
    status = "ungraded"
    if valid and reward in (0, 1):
        status = "pass" if reward == 1 else "fail"
    agent = read(trial / "agent/ollupi-items.json")
    data = dict(task=task, mode=mode, status=status, tests=len(tests),
                passed=sum(t.get("status") == "passed" for t in tests),
                exception=exc if not exc or re.fullmatch(r"[A-Za-z0-9_.]{1,96}", exc) else "other",
                seconds=elapsed(run.get("started_at"), run.get("finished_at")),
                events=list(events(agent.get("items", []), run.get("started_at"))))
    if source is None and task in TASKS:
        source = BUILD / "tb21-source/tasks" / task
    if source is not None:
        diag = diagnostics(trial, agent.get("turn") or {}, tests, source)
        if mode == "ollupi":
            state = sandbox.get("status")
            diag["sandbox"] = state if state in ("ready", "incompatible", "setup-failed", "preflight") else "unknown"
            diag["agent_started"] = bool(run.get("started_at"))
        data["diagnostics"] = diag
    return data


def harbor_command(task, mode, source, jobs, model):
    cmd = ["harbor", "run", "-p", str(source), "-i", task, "-n", "1",
           "--max-retries", "0", "--n-attempts", "1", "-o", str(jobs), "--job-name", task]
    if mode == "oracle":
        return cmd + ["-a", "oracle"]
    return cmd + ["-a", "tb21_agent:Ollupi", "-m", "local/" + model]


@contextmanager
def model_proxy(env, model):
    gateway = subprocess.check_output(
        ["docker", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}"],
        text=True).strip()
    token = secrets.token_hex(32)
    proxy_env = dict(TB_TOKEN=token, TB_BRIDGE=gateway, TB_BASE_URL=os.environ.get("TB_BASE_URL", ""),
                     TB_API_KEY=os.environ.get("TB_API_KEY", ""))
    with subprocess.Popen([BUILD / "tbproxy"], env=proxy_env, stdout=subprocess.PIPE, text=True) as proc:
        try:
            base = proc.stdout.readline().strip()
            if not base:
                raise RuntimeError("Could not start the model relay")
            req = urllib.request.Request(base + "/models", headers={"Authorization": "Bearer " + token})
            try:
                with urllib.request.urlopen(req, timeout=30) as response:
                    names = [r["id"] for r in json.load(response)["data"]]
                if not any(n == model or n.endswith("/" + model) for n in names):
                    raise ValueError()
            except Exception:
                raise RuntimeError("Check TB_BASE_URL, authentication, network and model ID") from None
            env.update(OLLUPI_API_KEY=token, OLLUPI_BASE_URL=base, OLLUPI_API="openai", OLLUPI_CONTEXT="131072")
            yield
        finally:
            proc.terminate()


def configure_model(env, model):
    env["OLLUPI_REQUEST_METRICS"] = "1"
    effort = os.environ.get("TB_REASONING_EFFORT", "")
    if effort not in ("", "default", "none", "minimal", "low", "medium", "high", "xhigh", "max"):
        raise ValueError("Invalid TB_REASONING_EFFORT")
    if effort and effort != "default":
        env["OLLUPI_REASONING_EFFORT"] = effort
    # Use a conservative output ceiling in either thinking mode. This leaves
    # 967232 tokens for input, below both published input limits.
    if model == "qwen4-35b-a3b":
        env.update(OLLUPI_CONTEXT="1000000", OLLUPI_OUTPUT="32768")


def run(task, mode, model, out):
    if task not in TASKS or mode not in MODES or not re.fullmatch(r"[A-Za-z0-9_.-]+", model):
        raise ValueError("Invalid task, mode or model")
    source = BUILD / "tb21-source/tasks"
    config = tomllib.loads((source / task / "task.toml").read_text())
    if config["task"]["name"] != "terminal-bench/" + task:
        raise ValueError("Unexpected task identity")
    jobs = HERE / "jobs" / "tb21-ci"
    if (jobs / task).exists():
        raise RuntimeError("Refusing to reuse a trial directory")
    jobs.mkdir(parents=True, exist_ok=True)
    out.mkdir(parents=True, exist_ok=True)
    cmd = harbor_command(task, mode, source, jobs, model)
    # Keep credentials and Actions control files outside Harbor and the task.
    env = {k: os.environ[k] for k in ("HOME", "PATH", "LANG", "TMPDIR") if k in os.environ}
    env.update(OLLUPI_EVAL_ARCH="amd64", OLLUPI_EVAL_PROFILE="container",
               PYTHONPATH=str(HERE / "harbor"), HF_HUB_DISABLE_TELEMETRY="1")
    with model_proxy(env, model) if mode == "ollupi" else nullcontext():
        if mode == "ollupi":
            configure_model(env, model)
        with (jobs / "harbor.log").open("w") as log:
            result = subprocess.run(cmd, env=env, stdout=log, stderr=subprocess.STDOUT)
    trials = list((jobs / task).glob("*__*"))
    if len(trials) != 1:
        raise RuntimeError(f"Harbor exited {result.returncode}, expected one trial, got {len(trials)}")
    data = summarize(trials[0], task, mode)
    data.update(model=model if mode == "ollupi" else None, harbor_exit=result.returncode,
                engine=os.environ.get("GITHUB_SHA"), dataset=os.environ["TB_REVISION"],
                sandbox=os.environ["SANDBOX_REVISION"], arch="amd64",
                timeout_s=config["agent"]["timeout_sec"])
    if mode == "ollupi":
        data["reasoning_effort"] = env.get("OLLUPI_REASONING_EFFORT")
        data["context"] = int(env["OLLUPI_CONTEXT"])
        data["output_limit"] = int(env["OLLUPI_OUTPUT"]) if "OLLUPI_OUTPUT" in env else None
    (out / (task + ".json")).write_text(json.dumps(data, indent=2) + "\n")
    print(f"{task}: {mode} {data['status']} ({data['passed']}/{data['tests']}), exception={data['exception']}")
    if result.returncode or data["status"] == "ungraded" or (mode == "oracle" and data["status"] != "pass"):
        raise SystemExit(1)


def report(tasks, mode, out, *, version="2.1"):
    rows = []
    for task in tasks:
        data = read(out / (task + ".json"))
        if data and (data["task"] != task or data["mode"] != mode):
            raise ValueError("Mismatched artifact")
        rows.append(data or dict(task=task, status="ungraded"))
    passed = sum(r["status"] == "pass" for r in rows)
    graded = sum(r["status"] in ("pass", "fail") for r in rows)
    title = "Oracle infrastructure check (no Ollupi score)" if mode == "oracle" else "Ollupi"
    print(f"## Terminal-Bench {version} · {title}\n")
    print(f"{passed} passed, {graded - passed} failed, {len(rows) - graded} ungraded.\n")
    print("| Task | Verdict | Tests passed | Agent seconds | Exception |")
    print("|---|---|---:|---:|---|")
    for r in rows:
        print(f"| {r['task']} | {r['status']} | {r.get('passed', 0)}/{r.get('tests', 0)} "
              f"| {r.get('seconds') or '—'} | {r.get('exception') or '—'} |")
    if mode == "ollupi" and any("diagnostics" in row for row in rows):
        print("\n| Task | Requests | HTTP retries | Cuts | Recoveries | Last outcome | Verifier |")
        print("|---|---:|---:|---:|---:|---|---|")
        for row in rows:
            d = row.get("diagnostics", {})
            calls = d.get("requests", [])
            last = calls[-1]["outcome"] if calls else "—"
            print(f"| {row['task']} | {len(calls)} | {d.get('retries', 0)} | {d.get('truncated', 0)} "
                  f"| {d.get('recoveries', 0)} | {last} | {d.get('verifier', '—')} |")
    if graded != len(rows):
        raise SystemExit(1)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["plan", "run", "report"])
    parser.add_argument("tasks")
    parser.add_argument("--mode", choices=MODES, default="oracle")
    parser.add_argument("--model", default="qwen4")
    parser.add_argument("--out", type=Path, default=BUILD / "tb21-results")
    args = parser.parse_args()
    if args.action == "plan":
        print(json.dumps(select(args.tasks)))
    elif args.action == "run":
        run(args.tasks, args.mode, args.model, args.out)
    else:
        report(select(args.tasks), args.mode, args.out)
