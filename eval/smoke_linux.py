"""Run inside an isolated disposable Linux container. No provider credentials."""
import hashlib
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import threading

KEY = "mock-private-meter-key"
TASK = "Read fixture.txt and report its contents."
MODEL = "example/test-model"
calls = []
waiting = threading.Event()
release = threading.Event()


class Meter(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps({"data": [{"id": MODEL}]}).encode())

    def do_POST(self):
        assert self.path == "/v1/chat/completions"
        assert self.headers["Authorization"] == "Bearer " + KEY
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        calls.append(body)
        if len(calls) == 3:
            self.send_error(400, "mock provider error")
            return
        if len(calls) == 4:
            waiting.set()
            release.wait(timeout=45)
            return
        if len(calls) == 1:
            fn = dict(name="read_file", arguments='{"path":"fixture.txt"}')
            delta = dict(tool_calls=[dict(index=0, id="read-1", type="function", function=fn)])
            finish = "tool_calls"
        else:
            delta = dict(content="fixture received")
            finish = "stop"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        chunk = dict(id="mock", object="chat.completion.chunk", model=MODEL, created=1,
                     choices=[dict(index=0, delta=delta, finish_reason=finish)],
                     usage=dict(prompt_tokens=42, completion_tokens=7, total_tokens=49))
        self.wfile.write(("data: " + json.dumps(chunk) + "\n\ndata: [DONE]\n\n").encode())


def smoke(archive, root, server):
    install = root / "install"
    with tarfile.open(archive) as tar:
        tar.extractall(install, filter="data")
    manifest = json.loads((install / "manifest.json").read_text())
    for binary, key in (("ollupi-eval", "engine_sha256"), ("ollupi-sandbox-linux", "runner_sha256")):
        assert hashlib.sha256((install / binary).read_bytes()).hexdigest() == manifest[key]
    agent = install / "ollupi-eval"
    task = root / "task"
    task.mkdir()
    (task / "fixture.txt").write_text("fixture-497")
    trace = root / "trajectory.json"
    env = dict(PATH=os.environ["PATH"], HOME=str(root), OLLUPI_EVAL_PROFILE="container",
               OLLUPI_MODEL=MODEL, OLLUPI_API_KEY=KEY, OLLUPI_BASE_URL=f"http://127.0.0.1:{server.server_port}/v1",
               OLLUPI_CONTEXT="262144", OLLUPI_OUTPUT="32768", OLLUPI_REASONING_EFFORT="low")

    def run(*args, check=True):
        return subprocess.run([agent, *args], env=env, cwd=task, input=TASK, text=True, timeout=45,
                              stdout=subprocess.PIPE, check=check)

    assert run("--version").stdout.strip() == manifest["version"]
    run("--check-sandbox")
    args = ["--task-file", "-", "--atif-trajectory", trace]
    run(*args, "--reasoning-effort", "high")
    assert len(calls) == 2
    for body in calls:
        assert body["model"] == MODEL and body["reasoning_effort"] == "high" and body["max_tokens"] == 32768
    assert "fixture-497" in json.dumps(calls[1]["messages"])
    raw = trace.read_text()
    assert KEY not in raw
    doc = json.loads(raw)
    assert doc["schema_version"] == "ATIF-v1.7"
    assert any(s["source"] == "user" and s["message"] == TASK for s in doc["steps"])
    step = next(s for s in doc["steps"] if s.get("tool_calls"))
    assert step["tool_calls"][0]["tool_call_id"] == step["observation"]["results"][0]["source_call_id"] == "read-1"
    assert "fixture-497" in step["observation"]["results"][0]["content"]
    assert step["reasoning_effort"] == "high" and doc["final_metrics"]["total_prompt_tokens"] == 84
    assert doc["steps"][-1]["message"] == "fixture received"
    trace.unlink()
    assert run(*args, check=False).returncode != 0
    failed = json.loads(trace.read_text())
    assert calls[-1]["reasoning_effort"] == "low"
    assert failed["extra"]["status"] not in ("completed", "inProgress")
    assert KEY not in trace.read_text()
    # Kill the whole process while the first generation is in flight.
    # There must already be an independently valid task snapshot on disk.
    trace.unlink()
    instruction = root / "task.txt"
    instruction.write_text(TASK)
    with subprocess.Popen([agent, "--task-file", instruction, "--atif-trajectory", trace,
                           "--reasoning-effort", "default"], env=env, cwd=task) as proc:
        try:
            assert waiting.wait(timeout=45)
            assert "reasoning_effort" not in calls[-1]
        finally:
            proc.kill()
            proc.wait()
            release.set()
    interrupted = json.loads(trace.read_text())
    assert interrupted["extra"]["status"] == "inProgress"
    assert any(s["source"] == "user" and s["message"] == TASK for s in interrupted["steps"])
    print(json.dumps([doc, failed, interrupted]))


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp, HTTPServer(("127.0.0.1", 0), Meter) as server:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            smoke(Path(sys.argv[1]), Path(tmp), server)
        finally:
            server.shutdown()
