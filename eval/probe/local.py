#!/usr/bin/env python3
"""Run offline probe tasks on macOS against the local Qwen4 endpoint."""

import argparse
import hashlib
import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
from datetime import datetime, timezone
from pathlib import Path

import delegation
import fixture
import tasks

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
JOBS = HERE.parent / "jobs"


def now():
    return datetime.now(timezone.utc).isoformat()


def stop_trial(proc):
    # Give the agent time to cancel active commands before forcing it to exit.
    proc.terminate()
    try:
        proc.wait(timeout=5)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait()

    # Commands have their own process groups. A server left by a completed
    # command still belongs to the private session created for this trial.
    for pid in map(int, subprocess.check_output(["/bin/ps", "-x", "-o", "pid="]).split()):
        try:
            if os.getsid(pid) == proc.pid:
                os.kill(pid, signal.SIGKILL)
        except ProcessLookupError:
            pass


def run_trial(binary, job, base, task, version, attempt):
    name = task["name"]
    print(now(), name, flush=True)
    trial = job / f"{name}__{attempt}"
    trial.mkdir()
    expect = trial / "expect.json"
    expect.write_text(json.dumps({"name": name, "checks": task["checks"]}, ensure_ascii=False))
    result = dict(task_name=name, agent_info=dict(name="ollupi", version=version, model_info=dict(name="local/qwen4")),
                  agent_execution=dict(started_at=now()))
    with tempfile.TemporaryDirectory(dir="/private/tmp") as tmp:
        root = Path(tmp)
        app = root / "app"
        shutil.copytree(base, app)
        (root / "agent").mkdir()
        env = dict(PATH="/opt/homebrew/bin:/usr/bin:/bin", HOME=tmp, TMPDIR=tmp, LANG="en_US.UTF-8")

        def sandbox(program, answers=None):
            return ["/usr/bin/sandbox-exec", "-D", f"TRIAL={tmp}", "-D", f"BINARY={program}",
                    "-D", "MODEL=yes" if answers is None else "MODEL=no",
                    "-D", f"EXPECT={answers or program}", "-f", HERE / "local.sb"]


        with (trial / "stdout.txt").open("w") as log:
            cmd = [*sandbox(binary), binary, "-out", root / "agent/ollupi-items.json"]
            agent_env = dict(env, OLLUPI_API_KEY="local", OLLUPI_MODEL="qwen4",
                             OLLUPI_BASE_URL="http://127.0.0.1:9931/v1", OLLUPI_INSTRUCTION=tasks.NEXT.join(task["messages"]))
            proc = subprocess.Popen(cmd, cwd=app, env=agent_env, stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
            try:
                if proc.wait(timeout=300):
                    result["exception_info"] = dict(exception_type="AgentError")
            except subprocess.TimeoutExpired:
                result["exception_info"] = dict(exception_type="AgentTimeoutError")
            finally:
                stop_trial(proc)
        result["agent_execution"]["finished_at"] = now()
        check = HERE / "check.py"
        cmd = [*sandbox(check, expect), sys.executable, "-I", check, "--local", expect]
        with (trial / "test-stdout.txt").open("w") as log:
            subprocess.run(cmd, cwd=app, env=env, stdout=log, stderr=subprocess.STDOUT, timeout=120, check=True)
        for sub, files in [("agent", ["ollupi-items.json", "ollupi-prompts.jsonl"]),
                           ("verifier", ["ctrf.json", "reward.txt"])]:
            (trial / sub).mkdir()
            for file in files:
                path = root / sub / file
                if path.is_file() and path.resolve() == path:
                    shutil.copyfile(path, trial / sub / file)
        (trial / "stdout.txt").rename(trial / "agent/ollupi.txt")
        (trial / "test-stdout.txt").rename(trial / "verifier/test-stdout.txt")
        (trial / "result.json").write_text(json.dumps(result, indent=2))
        print((trial / "verifier/test-stdout.txt").read_text().strip().splitlines()[-1], flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("-i", "--include", action="append", help="run only the named offline task (repeatable)")
    parser.add_argument("--attempts", type=int, default=1, help="attempts per task, each in a fresh workspace")
    parser.add_argument("--delegation", action="store_true", help="use the separate delegation trials")
    args = parser.parse_args()
    if args.attempts < 1:
        parser.error("expected a positive attempt count")
    if sys.platform != "darwin":
        parser.error("requires macOS sandbox-exec")
    job = JOBS / (datetime.now().strftime("%Y-%m-%d__%H-%M-%S") + "-local")
    with tempfile.TemporaryDirectory(dir="/private/tmp") as tmp:
        base = Path(tmp) / "fixture"
        if args.delegation:
            offline = delegation.cases(base)
        else:
            answers = fixture.build(base, with_code=False)
            offline = [t for t in tasks.tasks(answers) if t["tag"] != "web"]
            code = base / "code"
            code.mkdir()
            src = subprocess.check_output(["git", "archive", fixture.CODE_TAG], cwd=ROOT)
            subprocess.run(["tar", "-xf", "-"], cwd=code, input=src, check=True)
            shutil.rmtree(code / "eval")
            shutil.rmtree(code / "bench/results")
        if args.include and set(args.include) - {t["name"] for t in offline}:
            parser.error("unknown or online task")
        binary = Path(tmp) / "ollupi-eval"
        subprocess.run(["go", "build", "-tags", "sqlite_fts5", "-o", binary, "./eval"], cwd=ROOT, check=True)
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
        digest = hashlib.sha256(binary.read_bytes()).hexdigest()
        version = revision[:7] + "+local." + digest[:10]
        job.mkdir(parents=True)
        print(job, flush=True)
        selected = [t for t in offline if not args.include or t["name"] in args.include]
        setup = dict(revision=revision, binary_sha256=digest, version=version, fixture="delegation" if args.delegation else fixture.CODE_TAG,
                     model="local/qwen4", runner="macOS sandbox-exec", timeout=300,
                     tasks=[t["name"] for t in selected], attempts=args.attempts)
        (job / "setup.json").write_text(json.dumps(setup, indent=2) + "\n")
        for attempt in range(1, args.attempts + 1):
            for task in selected:
                run_trial(binary, job, base, task, version, attempt)


if __name__ == "__main__":
    main()
