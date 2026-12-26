"""Run one pinned Terminal-Bench 4.1.0 trial per disposable GitHub Actions VM."""

import argparse
import json
import os
import re
import subprocess
import tomllib
from contextlib import nullcontext
from pathlib import Path

import tb21

HERE = Path(__file__).resolve().parent
BUILD = HERE / "build"
TASKS = (HERE / "tb41-tasks.txt").read_text().splitlines()
MODES = tb21.MODES
DATASET = "terminal-bench/terminal-bench@4.1.0"
AGENT_TIMEOUT_MULTIPLIER = "0.5"


def select(value):
    names = TASKS if value.strip() == "all" else [s.strip() for s in value.split(",")]
    if not all(n in TASKS for n in names) or len(set(names)) != len(names):
        raise ValueError("Use all or distinct comma-separated names from eval/tb41-tasks.txt")
    return names


def harbor_command(task, mode, source, jobs, model):
    cmd = tb21.harbor_command(task, mode, source, jobs, model)
    if mode == "ollupi":
        cmd += ["--agent-timeout-multiplier", AGENT_TIMEOUT_MULTIPLIER]
    return cmd


def run(task, mode, model, out):
    if task not in TASKS or mode not in MODES or not re.fullmatch(r"[A-Za-z0-9_.-]+", model):
        raise ValueError("Invalid task, mode or model")
    source = BUILD / "tb41-source/terminal-bench"
    config = tomllib.loads((source / task / "task.toml").read_text())
    if config["task"]["name"] != "terminal-bench/" + task:
        raise ValueError("Unexpected task identity")
    jobs = HERE / "jobs" / "tb41-ci"
    if (jobs / task).exists():
        raise RuntimeError("Refusing to reuse a trial directory")
    jobs.mkdir(parents=True, exist_ok=True)
    out.mkdir(parents=True, exist_ok=True)
    cmd = harbor_command(task, mode, source, jobs, model)
    env = {k: os.environ[k] for k in ("HOME", "PATH", "LANG", "TMPDIR") if k in os.environ}
    env.update(
        OLLUPI_EVAL_ARCH="amd64",
        OLLUPI_EVAL_PROFILE="container",
        PYTHONPATH=str(HERE / "harbor"),
        HF_HUB_DISABLE_TELEMETRY="1",
    )
    with tb21.model_proxy(env, model) if mode == "ollupi" else nullcontext():
        with (jobs / "harbor.log").open("w") as log:
            result = subprocess.run(cmd, env=env, stdout=log, stderr=subprocess.STDOUT)
    trials = list((jobs / task).glob("*__*"))
    if len(trials) != 1:
        raise RuntimeError(f"Harbor exited {result.returncode}, expected one trial, got {len(trials)}")
    data = tb21.summarize(trials[0], task, mode)
    data.update(
        model=model if mode == "ollupi" else None,
        harbor_exit=result.returncode,
        engine=os.environ.get("GITHUB_SHA"),
        dataset=DATASET,
        sandbox=os.environ["SANDBOX_REVISION"],
        arch="amd64",
        timeout_s=config["agent"]["timeout_sec"] * float(AGENT_TIMEOUT_MULTIPLIER)
        if mode == "ollupi"
        else config["agent"]["timeout_sec"],
    )
    (out / (task + ".json")).write_text(json.dumps(data, indent=2) + "\n")
    print(f"{task}: {mode} {data['status']} ({data['passed']}/{data['tests']}), exception={data['exception']}")
    if result.returncode or data["status"] == "ungraded" or (mode == "oracle" and data["status"] != "pass"):
        raise SystemExit(1)


def report(tasks, mode, out):
    rows = []
    for task in tasks:
        data = tb21.read(out / (task + ".json"))
        if data and (data["task"] != task or data["mode"] != mode):
            raise ValueError("Mismatched artifact")
        rows.append(data or dict(task=task, status="ungraded"))
    passed = sum(r["status"] == "pass" for r in rows)
    graded = sum(r["status"] in ("pass", "fail") for r in rows)
    title = "Oracle infrastructure check (no Ollupi score)" if mode == "oracle" else "Ollupi"
    print(f"## Terminal-Bench 4.1.0 · {title}\n")
    print(f"{passed} passed, {graded - passed} failed, {len(rows) - graded} ungraded.\n")
    print("| Task | Verdict | Tests passed | Agent seconds | Exception |")
    print("|---|---|---:|---:|---|")
    for r in rows:
        print(
            f"| {r['task']} | {r['status']} | {r.get('passed', 0)}/{r.get('tests', 0)} "
            f"| {r.get('seconds') or '—'} | {r.get('exception') or '—'} |"
        )
    if graded != len(rows):
        raise SystemExit(1)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["plan", "run", "report"])
    parser.add_argument("tasks")
    parser.add_argument("--mode", choices=MODES, default="oracle")
    parser.add_argument("--model", default="qwen4")
    parser.add_argument("--out", type=Path, default=BUILD / "tb41-results")
    args = parser.parse_args()
    if args.action == "plan":
        print(json.dumps(select(args.tasks)))
    elif args.action == "run":
        run(args.tasks, args.mode, args.model, args.out)
    else:
        report(select(args.tasks), args.mode, args.out)
