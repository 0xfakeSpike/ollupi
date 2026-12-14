#!/usr/bin/env python3
"""Repeat the five-user experiment. Keep each process's output and summarize across runs."""

import argparse
import json
import platform
import statistics
import subprocess
import tempfile
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
ARGS = "users -users 4 -c 2 -heavy 64 -slots 16 -calls 2 -heavy-calls 2 -latency 80ms -jitter 0s -tool 10ms -d 4s".split()


def run(*cmd):
    return subprocess.check_output(cmd, cwd=ROOT, text=True).strip()


def limits(pair):
    return (0, 4) if pair % 2 == 0 else (4, 0)


def collect(out, pairs):
    revision = run("git", "rev-parse", "HEAD")
    if run("git", "status", "--porcelain", "--", "*.go", "go.mod", "go.sum"):
        raise SystemExit("Use a clean Go source tree so the recorded revision identifies the binary.")
    meta = dict(revision=revision, go=run("go", "version"), platform=platform.platform(),
                cpu=run("sysctl", "-n", "machdep.cpu.brand_string") if platform.system() == "Darwin" else platform.machine(),
                args=ARGS, pairs=pairs)
    out.mkdir(parents=True, exist_ok=False)
    (out / "setup.json").write_text(json.dumps(meta, indent=2) + "\n")
    with tempfile.TemporaryDirectory() as tmp:
        binary = Path(tmp) / "bench"
        subprocess.run(["go", "build", "-tags", "sqlite_fts5", "-o", binary, "./bench"], cwd=ROOT, check=True)
        for i in range(pairs):
            for pos, cap in enumerate(limits(i)):
                path = out / f"{i+1:02}-{pos+1}.txt"
                args = [*ARGS, "-user-slots", str(cap)]
                print(path, "cap", cap, flush=True)
                start = datetime.now().astimezone().isoformat(timespec="seconds")
                raw = run(binary, *args)
                path.write_text(f"# bench {' '.join(args)}\n# {start}\n{raw}\n")


def summary(out):
    meta = json.loads((out / "setup.json").read_text())
    if meta["pairs"] < 2 or meta["pairs"] % 2:
        raise ValueError("expected a positive even number of pairs")
    rows = {(cap, group): [] for cap in (0, 4) for group in ("others", "heavy")}
    for i in range(meta["pairs"]):
        for pos, expected in enumerate(limits(i), start=1):
            path = out / f"{i+1:02}-{pos}.txt"
            lines = path.read_text().splitlines()
            config, *groups = [dict(field.split("=") for field in line.split()) for line in lines[2:]]
            cap = int(config["user_slots"])
            if (cap != expected
                    or lines[0] != f"# bench {' '.join(meta['args'])} -user-slots {cap}"
                    or sorted(g["class"] for g in groups) != ["heavy", "others"]):
                raise ValueError(f"{path}: unexpected configuration or missing class")
            for g in groups:
                group = g["class"]
                if int(g["turns"]) <= 0 or int(config[group + "_failed_turns"]):
                    raise ValueError(f"{path}: empty or failed turns, inspect raw results")
                rows[cap, group].append(g)

    print("cap group metric n median min max")
    for (cap, group), runs in rows.items():
        for metric in ("wait_p50_ms", "wait_p99_ms", "turns"):
            values = [int(g[metric]) for g in runs]
            print(cap, group, metric, len(values), statistics.median(values), min(values), max(values))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--pairs", type=int, default=6)
    parser.add_argument("--report", action="store_true", help="read an existing experiment without running it")
    options = parser.parse_args()
    if not options.report:
        if options.pairs < 2 or options.pairs % 2:
            parser.error("use a positive even number of pairs to balance order")
        collect(options.directory, options.pairs)
    summary(options.directory)
