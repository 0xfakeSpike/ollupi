#!/usr/bin/env python3
"""Compare ollupi's latest version with the earlier ones on the trials under eval/jobs; see eval/README.md.

    python3 eval/report.py [--all]
"""

import argparse
import json
import re
from collections import Counter, defaultdict
from dataclasses import asdict, dataclass
from pathlib import Path

from trials import read_all


@dataclass
class Result:
    """A task's tested trials in one version, from the latest job that tested it."""

    passed: int
    runs: int
    minutes: float
    timeout: bool
    version: str
    responses: float
    calls: float
    input: float
    output: float

    @property
    def rate(self):
        return self.passed / self.runs

    def cell(self, tagged=False):
        mark = "pass" if self.passed == self.runs else "FAIL" if self.passed == 0 else f"{self.passed}/{self.runs}"
        return f"{mark} {self.minutes:4.1f}m" + (" T/O" if self.timeout else "") + (f" @{short(self.version)}" if tagged else "")

    def spent(self):
        if self.responses is None:
            return "-"
        return f"{self.responses:3.0f}r {self.calls:3.0f}t {self.input / 1000:5.0f}k/{self.output / 1000:3.0f}k"


def summarize(run):
    costs = [t.cost for t in run if t.cost]

    def mean(field):
        return sum(getattr(c, field) for c in costs) / len(costs) if costs else None

    return Result(sum(t.passed for t in run), len(run), sum(t.minutes or 0 for t in run) / len(run),
                  any(t.timeout for t in run), run[0].version,
                  mean("responses"), mean("calls"), mean("input"), mean("output"))


def short(version):
    """The commit of a version such as v0.12.1-7-gaeaf673-dirty+1a2b3c4d, with -dirty when it had changes."""
    m = re.search(r"-g([0-9a-f]+)(-dirty)?", version)
    if not m:
        return version
    suffix = re.search(r"\+(strict|container)\.(\w+)\.[a-f0-9]+\.([a-f0-9]+)$", version)
    return m.group(1) + (m.group(2) or "") + ("+" + suffix.group(3)[:7] if suffix else "")


def export_job(trials, path):
    """Keep per-attempt metrics, excluding prompts, tool data, local paths and credentials."""
    first = trials[0]
    setup = first.path.parent / "setup.json"
    meta = json.loads(setup.read_text()) if setup.is_file() else {}
    if "tasks" in meta and "attempts" in meta:
        expected = Counter({name: meta["attempts"] for name in meta["tasks"]})
        if Counter(t.task for t in trials) != expected:
            raise SystemExit("incomplete job: wait for every planned trial before exporting")
    records = []
    for t in sorted(trials, key=lambda t: t.path.name):
        checks = None
        if t.tested and t.task.startswith("probe-"):
            ctrf = json.loads((t.path / "verifier/ctrf.json").read_text())
            checks = len(ctrf["results"]["tests"])
        cost = asdict(t.cost) if t.cost else None
        if cost and cost["tree"] is None:
            del cost["tree"]  # Preserve the original root-only export format.
        records.append(dict(task=t.task, checks=checks, tested=t.tested, passed=t.passed if t.tested else None,
                            exception=t.exception, seconds=round(t.minutes * 60, 2) if t.minutes is not None else None,
                            cost=cost))
    report = dict(job=first.job, model=first.model, version=first.version,
                  tested=sum(t.tested for t in trials), passed=sum(t.tested and t.passed for t in trials),
                  trials=records)
    if first.timeout_policy:
        report["timeout_policy"] = first.timeout_policy
    if first.sandbox:
        report["sandbox"] = {k: first.sandbox[k] for k in ("engine_revision", "engine_sha256", "runner_revision",
                                                            "runner_sha256", "arch", "profile") if k in first.sandbox}
    if meta:
        report["setup"] = {k: meta[k] for k in ("revision", "binary_sha256", "fixture", "runner", "timeout") if k in meta}
    with path.open("x") as f:
        json.dump(report, f, indent=2)
        f.write("\n")


def main():
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument("--all", action="store_true", help="a column for every version, instead of the latest against before")
    p.add_argument("--job", help="only this job directory name under eval/jobs")
    p.add_argument("--export", type=Path, help="write per-trial metrics for --job to a new JSON file")
    a = p.parse_args()
    if a.export and not a.job:
        p.error("--export requires --job")

    trials = defaultdict(list)
    for t in read_all(job=a.job):
        trials[t.version, t.model, t.timeout_policy].append(t)
    if not trials:
        raise SystemExit("no trials under eval/jobs")
    if a.export:
        if len(trials) != 1:
            p.error("export one model, version and timeout policy at a time")
        export_job(next(iter(trials.values())), a.export)
    versions = sorted(trials, key=lambda v: trials[v][-1].job)

    def conditions(v):
        return v[1], v[2], trials[v][-1].sandbox.get("profile")

    if not a.all:
        latest_conditions = conditions(versions[-1])
        versions = [v for v in versions if conditions(v) == latest_conditions]
    tasks = sorted({t.task for v in versions for t in trials[v]})

    results, untested = {}, {}
    for v in versions:
        for task in tasks:
            mine = [t for t in trials[v] if t.task == task]
            if not mine:
                continue
            latest_job = mine[-1].job
            mine = [t for t in mine if t.job == latest_job]
            tested = [t for t in mine if t.tested]
            missing = [(t.path, t.exception) for t in mine if not t.tested]
            if missing:
                untested[v, task] = missing
            if tested:
                results[v, task] = summarize(tested)

    def column(v):
        cells = {task: results[v, task].cell() if (v, task) in results else
                 "not tested" if (v, task) in untested else "-" for task in tasks}
        label = f"{v[0]} · {v[1]}" + (f" · {v[2]}" if v[2] else "")
        return label, cells, {task: results.get((v, task)) for task in tasks}

    latest = versions[-1]
    if a.all or len(versions) == 1:
        columns = [column(v) for v in versions]
    else:
        before = {task: next((results[v, task] for v in reversed(versions[:-1]) if (v, task) in results), None)
                  for task in tasks}
        cells = {task: r.cell(tagged=True) if r else "-" for task, r in before.items()}
        columns = [("before", cells, before), column(latest)]
        untested = {k: path for k, path in untested.items() if k[0] == latest}

    compare = len(columns) == 2 and len({conditions(v) for v in versions}) == 1
    width = max(map(len, tasks)) + 2
    widths = [max(len(label), 16) + 2 for label, _, _ in columns]
    print("task".ljust(width) + "".join(label.rjust(w) for (label, _, _), w in zip(columns, widths))
          + ("   change" if compare else ""))
    for task in tasks:
        line = task.ljust(width) + "".join(cells[task].rjust(w) for (_, cells, _), w in zip(columns, widths))
        if compare and all(r[task] for _, _, r in columns):
            was, now = (r[task].rate for _, _, r in columns)
            line += "   fixed" if now > was else "   BROKE" if now < was else ""
        print(line)
    print("\nspent, the mean of a task's trials: model responses, tool calls, input/output tokens")
    for task in tasks:
        line = task.ljust(width) + "".join((r[task].spent() if r[task] else "-").rjust(w)
                                           for (_, _, r), w in zip(columns, widths))
        if compare and all(r[task] and r[task].input for _, _, r in columns):
            was, now = (r[task].input for _, _, r in columns)
            line += f"   {100 * (now - was) / was:+.0f}% input"
        print(line)
    print()
    for label, _, r in columns:
        done = [x for x in r.values() if x]
        print(f"{label}: {sum(x.rate for x in done):g}/{len(done)} passed, {sum(x.minutes for x in done):.1f} agent minutes")
    if compare:
        both = [task for task in tasks if all(r[task] for _, _, r in columns)]
        if both:
            was, now = (sum(r[task].rate for task in both) for _, _, r in columns)
            print(f"on the {len(both)} tasks both tested: {was:g} passed before, {now:g} now")
    if untested:
        print("\nNot tested (no valid judgment):")
        for ((version, _, _), _), paths in untested.items():
            for path, reason in paths:
                print(f"  {version}  {reason or 'unverified'}  {path}")


if __name__ == "__main__":
    main()
