"""Rebuild the per-task history from archived runs, never from merged snapshots."""

import json
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parent
RESULTS = ROOT / "results"
LABEL = {"pass": "通过", "fail": "未通过", "ungraded": "未判分"}


def read(path):
    return json.loads(path.read_text(encoding="utf-8"))


def tb20(directory):
    # Smoke trials, verifier replays and interrupted jobs have separate protocols.
    runs = []
    for name in ("baseline", "recovery"):
        path = f"{name}/progress.json"
        data = read(directory / path)
        if not runs:
            revision = data["commit"]
            tasks = [k for k, v in data["tasks"].items() if v["status"] != "excluded"]
        if data["commit"] != revision:
            raise ValueError(f"{path}: dataset changed")
        rows = {}
        for task, row in data["tasks"].items():
            status = row["status"]
            if status not in {"pending", "ready", "excluded"}:
                rows[task] = "ungraded" if status == "unverified" else status
        runs.append((name, path, rows))
    return tasks, runs


def tb21(directory):
    tasks = (ROOT / "tb21-tasks.txt").read_text().splitlines()
    local = read(directory / "local/results.json")
    runs = []
    ci = []
    for run in (directory / "ci/runs").iterdir():
        if run.is_dir():
            data = read(run / "results.json")
            if str(data["run_id"]) != run.name:
                raise ValueError(f"{run}: wrong run ID")
            ci.append(data)
    for data in [local, *sorted(ci, key=lambda d: d["started_at"])]:
        name = "本地" if data is local else str(data["run_id"])
        path = "local/results.json" if data is local else f"ci/runs/{name}/results.json"
        if data["dataset_revision"] != local["dataset_revision"]:
            raise ValueError(f"{path}: dataset changed")
        rows = {}
        for row in data["trials"]:
            task = row["task"]
            if task in rows or row.get("mode", "ollupi") != "ollupi":
                raise ValueError(f"{path}: duplicate or non-agent trial for {task}")
            rows[task] = row["status"]
        runs.append((name, path, rows))
    return tasks, runs


def render(version, tasks, runs):
    history = {task: [] for task in tasks}
    if len(history) != len(tasks):
        raise ValueError("Duplicate task in manifest")
    lines = [
        f"# Terminal-Bench {version} 逐题记录", "",
        "[返回版本汇总](README.md) · 按运行顺序排列。未判分也算一次记录，空缺用「—」表示。", "",
        "| 运行 | 记录 | 新题 | 重跑 | 通过 | 未通过 | 未判分 |",
        "|---|---:|---:|---:|---:|---:|---:|",
    ]
    for name, path, rows in runs:
        counts = Counter(rows.values())
        if rows.keys() - history.keys() or counts.keys() - LABEL.keys():
            raise ValueError(f"{path}: unexpected task or status")
        new = sum(not history[task] for task in rows)
        lines.append(f"| [{name}]({path}) | {len(rows)} | {new} | {len(rows) - new} | "
                     f"{counts['pass']} | {counts['fail']} | {counts['ungraded']} |")
        for task, status in rows.items():
            history[task].append(status)

    covered = [h for h in history.values() if h]
    total = sum(map(len, covered))
    repeated = sum(len(h) > 1 for h in covered)
    lines += ["", f"{total} 次记录覆盖 {len(covered)} 题，其中 {repeated} 题重跑，共 {total - len(covered)} 次重跑。", "",
              "| 每题取一次 | 通过 | 未通过 | 未判分 | 已判分通过率 |", "|---|---:|---:|---:|---:|"]
    for index, label in [(0, "首次"), (-1, "最新")]:
        counts = Counter(h[index] for h in covered)
        graded = counts["pass"] + counts["fail"]
        rate = f"{counts['pass'] / graded:.2%}" if graded else "—"
        lines.append(f"| {label} | {counts['pass']} | {counts['fail']} | {counts['ungraded']} | {rate} |")

    names = " | ".join(name for name, _, _ in runs)
    lines += ["", f"| 题目 | {names} | 最新 |", "|---|" + "---|" * (len(runs) + 1)]
    for task, statuses in history.items():
        cells = []
        for _, path, rows in runs:
            cell = LABEL[rows[task]] if task in rows else "—"
            if task in rows and path.startswith("ci/"):
                trace = Path(path).parent / "trials" / f"{task}.json"
                cell = f"[{cell}]({trace.as_posix()})"
            cells.append(cell)
        latest = LABEL[statuses[-1]] if statuses else "—"
        lines.append(f"| `{task}` | " + " | ".join(cells) + f" | {latest} |")
    return "\n".join(lines) + "\n"


if __name__ == "__main__":
    for version, load in [("2.0", tb20), ("2.1", tb21)]:
        directory = RESULTS / f"terminal-bench-{version}"
        report = render(version, *load(directory))
        (directory / "attempts.md").write_text(report, encoding="utf-8")
