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


def trial_runs(directory, first_path, fields):
    first = read(directory / first_path)
    runs = []
    ci = []
    seen = {str(first.get("run_id"))}
    for run in directory.glob("ci/runs/*"):
        if run.is_dir():
            data = read(run / "results.json")
            if str(data["run_id"]) != run.name or run.name in seen:
                raise ValueError(f"{run}: wrong or duplicate run ID")
            seen.add(run.name)
            ci.append(data)
    for data in sorted([first, *ci], key=lambda d: (d.get("started_at", ""), d.get("run_id", 0))):
        name = str(data.get("run_id", "本地"))
        path = first_path if data is first else f"ci/runs/{name}/results.json"
        if any(data[key] != first[key] for key in fields):
            raise ValueError(f"{path}: dataset or time limit changed")
        rows = {}
        for row in data["trials"]:
            task = row["task"]
            if task in rows or row.get("mode", "ollupi") != "ollupi":
                raise ValueError(f"{path}: duplicate or non-agent trial for {task}")
            rows[task] = row["status"]
        runs.append((name, path, rows))
    return runs


def tb21(directory):
    tasks = (ROOT / "tb21-tasks.txt").read_text().splitlines()
    return tasks, trial_runs(directory, "local/results.json", ("dataset_revision",))


def tb41(directory):
    tasks = (ROOT / "tb41-tasks.txt").read_text().splitlines()
    return tasks, trial_runs(directory, "results.json", ("dataset", "agent_timeout_multiplier"))


def rate(counts):
    graded = counts["pass"] + counts["fail"]
    return f"{counts['pass'] / graded:.2%}" if graded else "—"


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
        lines.append(f"| {label} | {counts['pass']} | {counts['fail']} | {counts['ungraded']} | {rate(counts)} |")

    names = " | ".join(name for name, _, _ in runs)
    lines += ["", f"| 题目 | {names} | 最新 |", "|---|" + "---|" * (len(runs) + 1)]
    for task, statuses in history.items():
        cells = []
        for _, path, rows in runs:
            cell = LABEL[rows[task]] if task in rows else "—"
            if task in rows and (path.startswith("ci/") or path == "results.json"):
                trace = Path(path).parent / "trials" / f"{task}.json"
                cell = f"[{cell}]({trace.as_posix()})"
            cells.append(cell)
        latest = LABEL[statuses[-1]] if statuses else "—"
        lines.append(f"| `{task}` | " + " | ".join(cells) + f" | {latest} |")
    return "\n".join(lines) + "\n"


def overview(benchmarks):
    lines = [
        "| Terminal-Bench | 最新通过 / 已判分 | 通过率 | 未通过 | 未判分 | 覆盖题数 | 重跑次数 | 首次通过 / 已判分 |",
        "|---|---:|---:|---:|---:|---:|---:|---:|",
    ]
    changes = ["## 各版本最近一轮", "",
               "| 版本 | 本轮作答 | 通过 | 未通过 | 未判分 | 累计通过数变化 | 累计未判分变化 |",
               "|---|---:|---:|---:|---:|---:|---:|"]
    pending = []
    for version, runs in benchmarks.items():
        folder = f"terminal-bench-{version}"
        label = "4.1.0" if version == "4.1" else version
        name, path, rows = runs[-1]
        first = {task: status for _, _, batch in reversed(runs) for task, status in batch.items()}
        latest = {task: status for _, _, batch in runs[:-1] for task, status in batch.items()}
        previous = Counter(latest.values())
        latest.update(rows)
        initial = Counter(first.values())
        current = Counter(latest.values())
        retries = sum(len(rows) for _, _, rows in runs) - len(latest)
        lines.append(
            f"| [{label}]({folder}/README.md) | **{current['pass']}/{len(latest) - current['ungraded']}** "
            f"| **{rate(current)}** | {current['fail']} | {current['ungraded']} | {len(latest)} "
            f"| [{retries}]({folder}/attempts.md) | {initial['pass']}/{len(first) - initial['ungraded']} |"
        )
        counts = Counter(rows.values())
        link = f"https://github.com/ollupi/ollupi/actions/runs/{name}" if name.isdigit() else f"{folder}/{path}"
        changes.append(
            f"| [{label}]({link}) | {len(rows)} | {counts['pass']} | {counts['fail']} | {counts['ungraded']} "
            f"| {previous['pass']} → {current['pass']} | {previous['ungraded']} → {current['ungraded']} |"
        )
        ungraded = [f"`{task}`" for task, status in latest.items() if status == "ungraded"]
        if ungraded:
            pending.append(f"- {label}　" + "、".join(ungraded))
    return "\n".join(lines + [""] + changes + ["", "## 仍未判分", ""] + (pending or ["全部已判分。"]))


def merged41(directory, tasks, runs):
    latest = {}
    for _, path, _ in runs:
        data = read(directory / path)
        for row in data["trials"]:
            latest[row["task"]] = dict(row, run_id=data["run_id"], context=data["context"])
    counts = Counter(row["status"] for row in latest.values())
    graded = counts["pass"] + counts["fail"]
    return dict(dataset=data["dataset"], covered_tasks=len(latest), passed=counts["pass"],
                failed=counts["fail"], ungraded=counts["ungraded"], graded=graded,
                pass_rate_graded=round(100 * counts["pass"] / graded, 2) if graded else None,
                pass_rate_covered=round(100 * counts["pass"] / len(latest), 2) if latest else None,
                results=[latest[task] for task in tasks if task in latest])


def add_summary(outputs, path, summary):
    text = path.read_text(encoding="utf-8")
    # Older archives have hand-written summaries. Only update marked blocks.
    if "<!-- summary -->" not in text and "<!-- /summary -->" not in text:
        return
    before, body = text.split("<!-- summary -->")
    _, after = body.split("<!-- /summary -->")
    outputs[path] = before + "<!-- summary -->\n\n" + summary + "\n\n<!-- /summary -->" + after


def reports():
    outputs = {}
    benchmarks = {}
    for version, load in [("4.1", tb41), ("2.1", tb21), ("2.0", tb20)]:
        directory = RESULTS / f"terminal-bench-{version}"
        tasks, runs = load(directory)
        benchmarks[version] = runs
        history = render(version, tasks, runs)
        # The original 4.1 archive has one run and no derived snapshots.
        if version == "4.1" and len(runs) == 1:
            continue
        outputs[directory / "attempts.md"] = history
        if version == "4.1":
            merged = merged41(directory, tasks, runs)
            outputs[directory / "merged.json"] = json.dumps(merged, indent=2) + "\n"
            counts = Counter(row["status"] for row in merged["results"])
            summary = (
                f"按每题最新记录合并，{merged['covered_tasks']} 题中 **{counts['pass']} 题通过，"
                f"{counts['fail']} 题未通过，{counts['ungraded']} 题未判分**。"
                f"已判分通过率为 **{rate(counts)}**。查看[合并数据](merged.json)。"
            )
            add_summary(outputs, directory / "README.md", summary)
    add_summary(outputs, RESULTS / "README.md", overview(benchmarks))
    return outputs


if __name__ == "__main__":
    for path, report in reports().items():
        path.write_text(report, encoding="utf-8")
