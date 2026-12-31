"""One DeepSWE v1.1 trial on a disposable Linux Actions runner."""

import argparse
import hashlib
import http.client
import http.server
import json
import os
import re
import secrets
import shutil
import socket
import subprocess as sp
import sys
import tempfile
import threading
import time
import tomllib
import urllib.parse
import urllib.request
from contextlib import contextmanager
from pathlib import Path

import tb21
from deepswe_bridge import serve
from harbor.runner_build import checked_pair

HERE = Path(__file__).resolve().parent
BUILD = HERE / "build"
RESULTS = BUILD / "deepswe-results"
CONFIG = json.loads((HERE / "deepswe-lite.json").read_text())
TASKS = CONFIG["tasks"]
SETUPS = CONFIG["setups"]
MODES = ("probe", "tb", *SETUPS)
METER_SHA = "e0e57fd4df50ccbf18bda3f50e9dd8640d125dc449f503390ef661bf51041cfe"


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def select(value):
    names = TASKS if value.strip() == "all" else [v.strip() for v in value.split(",")]
    require(
        len(names) == len(set(names)) and all(n in TASKS for n in names),
        "Use all or distinct task names from eval/deepswe-lite.json",
    )
    return names


def task_config(folder):
    task = tomllib.loads((folder / "task.toml").read_text())
    v, e, g = task["verifier"], task["environment"], task["agent"]
    require(
        task["metadata"]["task_id"] == folder.name
        and folder.name in TASKS
        and g["network_mode"] == v["network_mode"] == "no-network"
        and v["environment_mode"] == "separate"
        and g["timeout_sec"] == 10800
        and v["timeout_sec"] == 1800
        and (e["cpus"], e["memory_mb"], e["storage_mb"]) == (2, 8192, 20480)
        and "FROM " + e["docker_image"] + "\n" in (folder / "tests/Dockerfile").read_text()
        and " HEAD " in v["collect"][0]["command"],
        "Unexpected task configuration",
    )
    return task


def fetch_meter():
    url = (
        "https://huggingface.co/spaces/harness-hub/harness-leaderboard/raw/"
        + CONFIG["space"]
        + "/hlb/data/meter.py"
    )
    with urllib.request.urlopen(url, timeout=60) as response:
        content = response.read()
    require(hashlib.sha256(content).hexdigest() == METER_SHA, "Unexpected HF Meter revision")
    (BUILD / "meter.py").write_bytes(content)


@contextmanager
def meter(setup, out):
    key = "local-" + secrets.token_hex(24)
    token = os.environ.pop("HF_TOKEN", "")
    require(token, "Set HF_TOKEN for HF inference")
    script = BUILD / "meter.py"
    require(hashlib.sha256(script.read_bytes()).hexdigest() == METER_SHA, "Unexpected Meter digest")
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    with tempfile.TemporaryDirectory() as tmp:
        sec = Path(tmp) / "key"
        sec.write_text(json.dumps({"token": token, "sandbox_key": key}))
        args = [
            sys.executable,
            "-I",
            str(script),
            "--port",
            str(port),
            "--effort",
            setup["effort"],
            "--model",
            setup["model"],
            "--log",
            str(out / "meter.jsonl"),
            "--reply-limits",
            json.dumps(setup["limits"]),
            "--secrets-file",
            str(sec),
        ]
        if setup["model"] != setup["upstream"]:
            args += [
                "--route-model",
                json.dumps({"from": setup["model"], "to": setup["upstream"], "fallback": None}),
            ]
        proc = sp.Popen(args)
        try:
            for _ in range(100):
                require(proc.poll() is None, "Meter exited")
                conn = http.client.HTTPConnection("127.0.0.1", port, timeout=2)
                try:
                    conn.request("GET", "/hlb-health")
                    if conn.getresponse().read() == b"ok" and not sec.exists():
                        break
                except OSError:
                    pass
                finally:
                    conn.close()
                time.sleep(0.05)
            else:
                raise RuntimeError("Meter did not start")
            yield key, ("127.0.0.1", port)
        finally:
            proc.terminate()
            proc.wait(timeout=10)


class HealthCheck(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(204)
        self.end_headers()

    def log_message(self, *args):
        pass


@contextmanager
def endpoint(mode, out):
    if mode == "probe":
        # Exercise the container's complete network path with a local health endpoint.
        with http.server.HTTPServer(("127.0.0.1", 0), HealthCheck) as server:
            threading.Thread(target=server.serve_forever, daemon=True).start()
            try:
                yield {}, server.server_address
            finally:
                server.shutdown()
    elif mode == "tb":
        model = os.environ["TB_MODEL"]
        require(re.fullmatch(r"[a-zA-Z0-9_.-]+", model), "Invalid TB_MODEL")
        env = {"OLLUPI_MODEL": model}
        with tb21.model_proxy(env, model):
            tb21.configure_model(env, model)
            url = urllib.parse.urlsplit(env["OLLUPI_BASE_URL"])
            env["OLLUPI_BASE_URL"] = "http://127.0.0.1:8787/v1"
            yield env, (url.hostname, url.port)
    else:
        setup = SETUPS[mode]
        with meter(setup, out) as (key, dest):
            yield (
                {
                    "OLLUPI_API_KEY": key,
                    "OLLUPI_API": "openai",
                    "OLLUPI_MODEL": setup["model"],
                    "OLLUPI_BASE_URL": "http://127.0.0.1:8787/reasoning-content/v1",
                    "OLLUPI_CONTEXT": setup["limits"]["context_window"],
                    "OLLUPI_OUTPUT": setup["limits"]["max_output_tokens"],
                    "OLLUPI_REASONING_EFFORT": setup["effort"],
                },
                dest,
            )


@contextmanager
def relay(dest):
    with tempfile.TemporaryDirectory(dir="/tmp") as tmp:
        path = str(Path(tmp) / "meter.sock")
        with serve(path, dest) as server:
            os.chmod(path, 0o666)
            try:
                yield ["--mount", "type=bind,src=" + path + ",dst=/tmp/model.sock,readonly"]
            finally:
                server.shutdown()


def docker(*args, timeout=180, **kw):
    return sp.run(["docker", *map(str, args)], check=kw.pop("check", True), timeout=timeout, **kw)


@contextmanager
def box(image, mounts=()):
    name = "ollupi-ds-" + secrets.token_hex(8)
    try:
        docker(
            "run",
            "-d",
            "--name",
            name,
            "--pull=never",
            "--platform=linux/amd64",
            "--cpus=2",
            "--memory=8192m",
            "--memory-swap=8192m",
            "--network=none",
            "--workdir=/app",
            "--entrypoint=/bin/sh",
            *mounts,
            image,
            "-c",
            "exec sleep infinity",
            stdout=sp.DEVNULL,
        )
        yield name
    finally:
        docker("rm", "-f", name, check=False, stdout=sp.DEVNULL)


def save(container, source, path):
    with path.open("wb") as f:
        docker("exec", container, "cat", source, stdout=f)


def install(b, folder, base):
    docker("exec", b, "mkdir", "-p", "/installed-agent", "/logs/agent", "/logs/artifacts")
    for src, name in [
        ("ollupi-eval-linux-amd64", "ollupi-eval"),
        ("ollupi-sandbox-linux-amd64", "ollupi-sandbox-linux"),
    ]:
        docker("cp", BUILD / src, b + ":/installed-agent/" + name)
    docker("cp", folder / "instruction.md", b + ":/tmp/task.md")
    docker(
        "exec",
        b,
        "sh",
        "-ec",
        """git config --global --add safe.directory /app
test "$(git rev-parse HEAD)" = "$1"
git config --local user.name 'Ollupi Eval'
git config --local user.email 'eval@example.invalid'
git var GIT_AUTHOR_IDENT >/dev/null
git var GIT_COMMITTER_IDENT >/dev/null
OLLUPI_EVAL_PROFILE=container /installed-agent/ollupi-eval --check-sandbox""",
        "check",
        base,
    )


def check_bridge(b, mode):
    docker("cp", HERE / "deepswe_bridge.py", b + ":/tmp/bridge.py")
    docker("exec", "-d", b, "python3", "/tmp/bridge.py", "/tmp/model.sock")
    docker(
        "exec",
        b,
        "python3",
        "-c",
        """import time, http.client, sys
for _ in range(30):
    try:
        c=http.client.HTTPConnection("127.0.0.1",8787,timeout=2)
        c.request("GET","/hlb-health")
        if c.getresponse().status==int(sys.argv[1]):
            break
    except (OSError, http.client.HTTPException):
        pass
    finally:
        c.close()
    time.sleep(.2)
else: raise RuntimeError("Model relay unavailable")""",
        {"probe": "204", "tb": "404"}.get(mode, "200"),
    )


def run_agent(b, env, out):
    env.update(OLLUPI_EVAL_PROFILE="container", OLLUPI_EVAL_SKILLS_DIR="")
    flags = [arg for n, value in env.items() for arg in ("-e", f"{n}={value}")]
    with (out / "agent.log").open("wb") as log:
        run = docker(
            "exec",
            *flags,
            b,
            "timeout",
            "-k",
            "5",
            "10800",
            "/installed-agent/ollupi-eval",
            "--task-file",
            "/tmp/task.md",
            "--atif-trajectory",
            "/logs/agent/trajectory.json",
            stdout=log,
            stderr=sp.STDOUT,
            check=False,
            timeout=10900,
        )
    require(run.returncode in (0, 124, 137), "Agent execution failed")
    docker("exec", b, "test", "-s", "/logs/agent/trajectory.json")
    return run.returncode


def grade(image, folder, out):
    # Same base and four COPYs as the pinned tests/Dockerfile. Only this VM's
    # fresh verifier sees tests. The sole agent artifact is the committed patch.
    with box(image) as v:
        docker("exec", v, "mkdir", "-p", "/tests", "/logs/artifacts", "/logs/verifier")
        for name in ["test.sh", "test.patch", "grader.py", "config.json"]:
            docker("cp", folder / "tests" / name, v + ":/tests/" + name)
        docker("cp", out / "model.patch", v + ":/logs/artifacts/model.patch")
        docker("exec", v, "chmod", "755", "/tests/test.sh")
        with (out / "verifier.log").open("wb") as log:
            docker("exec", v, "bash", "/tests/test.sh", timeout=1800, stdout=log, stderr=sp.STDOUT)
        save(v, "/logs/verifier/reward.json", out / "reward.json")
    reward = json.loads((out / "reward.json").read_text())["reward"]
    require(type(reward) in (float, int) and reward in (0, 1), "Invalid verifier reward")
    return int(reward)


def trial(row, out):
    task, mode = row["task"], row["mode"]
    folder = BUILD / "deep-swe" / "tasks" / task
    config = task_config(folder)
    pair = checked_pair(BUILD, "amd64", "container")
    require(pair["engine_revision"] == os.environ["GITHUB_SHA"], "Unexpected agent revision")
    image = config["environment"]["docker_image"]
    row["stage"] = "pull"
    docker("pull", "--platform=linux/amd64", image, timeout=1800, stdout=sp.DEVNULL)
    image_id = docker(
        "image", "inspect", "-f", "{{.Id}}", image, capture_output=True, text=True
    ).stdout.strip()
    row["stage"] = "disk"
    require(
        shutil.disk_usage("/var/lib/docker").free >= 20 * 1024**3,
        "Need 20 GiB free after pulling the task image",
    )
    row["stage"] = "endpoint"
    with endpoint(mode, out) as (env, dest), relay(dest) as mounts, box(image_id, mounts) as b:
        row["stage"] = "install"
        install(b, folder, config["metadata"]["base_commit_hash"])
        row["stage"] = "bridge"
        check_bridge(b, mode)
        if mode != "probe":
            row["stage"] = "agent"
            row["agent_exit"] = run_agent(b, env, out)
        row["stage"] = "collect"
        collect = config["verifier"]["collect"][0]
        docker("exec", b, "sh", "-ec", collect["command"], timeout=collect["timeout_sec"])
        save(b, "/logs/artifacts/model.patch", out / "model.patch")
        row["patch_bytes"] = (out / "model.patch").stat().st_size
    if mode in SETUPS:
        row["stage"] = "inference"
        calls = (json.loads(line) for line in (out / "meter.jsonl").read_text().splitlines())
        require(
            any(r.get("status") == 200 and r.get("effort_sent") == SETUPS[mode]["effort"] for r in calls),
            "No successful HF model response",
        )
    row["stage"] = "verifier"
    reward = grade(image_id, folder, out)
    if mode == "probe":
        require(reward == 0 and not row["patch_bytes"], "Unexpected empty patch result")
        row["status"] = "checked"
    else:
        row["status"] = "pass" if reward else "fail"
    row["stage"] = "done"


def run(task, mode):
    require(task in TASKS, "Unknown task")
    row = {
        "task": task,
        "mode": mode,
        "stage": "setup",
        "status": "ungraded",
        "revision": os.environ["GITHUB_SHA"],
    }
    start = time.monotonic()
    RESULTS.mkdir(parents=True, exist_ok=True)
    try:
        with tempfile.TemporaryDirectory() as tmp:
            trial(row, Path(tmp))
    finally:
        row["seconds"] = round(time.monotonic() - start, 1)
        (RESULTS / (task + ".json")).write_text(json.dumps(row, indent=2) + "\n")
        print(json.dumps(row), flush=True)


def report(names, mode):
    passed = complete = 0
    print(f"## DeepSWE v1.1 · {mode} · {CONFIG['subset']}\n")
    print("| Task | Outcome | Stage | Patch bytes | Seconds |\n|---|---|---|---:|---:|")
    for task in names:
        f = RESULTS / (task + ".json")
        row = json.loads(f.read_text()) if f.exists() else {}
        if row:
            require(
                (row["mode"], row["task"], row["revision"]) == (mode, task, os.environ["GITHUB_SHA"]),
                "Wrong trial",
            )
        status = row.get("status", "missing")
        complete += status in (("checked",) if mode == "probe" else ("pass", "fail"))
        passed += status == "pass"
        print(
            f"| {task} | {status} | {row.get('stage', '-')} | {row.get('patch_bytes', '-')} | {row.get('seconds', '-')} |"
        )
    print(f"\nCompleted {complete}/{len(names)}. Ungraded or missing {len(names) - complete}.")
    require(complete == len(names), "Incomplete run")
    if mode != "probe":
        print(
            f"\nPassed {passed}/{complete} ({passed / complete:.2%}) on this selection with a single model."
        )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=["plan", "run", "report"])
    parser.add_argument("tasks")
    parser.add_argument("--mode", choices=MODES, required=True)
    args = parser.parse_args()
    if args.command == "plan":
        print(json.dumps(select(args.tasks)))
    elif args.command == "run":
        run(args.tasks, args.mode)
    else:
        report(select(args.tasks), args.mode)


if __name__ == "__main__":
    main()
