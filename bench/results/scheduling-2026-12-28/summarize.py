"""Read JSON output from the archived users driver and write one row per cohort."""
import csv
import json
import sys
from pathlib import Path


def percentile(values, p):
    return round(sorted(values)[len(values) * p // 100] / 1000, 1)


def cohorts(path, runs):
    run = json.loads(path.read_text())
    args = dict(zip(run["cmd"][1::2], run["cmd"][2::2]))
    turns = run["turns_us"]
    start = run["warm_ms"] * 1000
    stop = start + run["duration_ms"] * 1000
    heavy = int(args["-h"])
    count = int(args["-n"])
    shared = int(args.get("-shared", 0))
    limit = shared or heavy * int(args["-hc"]) + 32
    assert len({t["Tag"] for t in turns}) == len(turns)
    assert sum(t["Tag"].endswith("#0") for t in turns) == heavy * count + 32
    assert run["peak"] <= limit and run["failed"] == run["refused"] == 0
    assert run["tools"] == sum(t["Tool"] >= 0 for t in turns)
    assert all(0 <= t["Start"] <= t["Model"] <= t["Finish"] for t in turns)
    runs.append(dict(heavy_users=heavy, sessions_each=count, shared=shared,
                     long_tool=args.get("-long", "0"), turns=len(turns), tools=run["tools"],
                     peak=run["peak"], failed=run["failed"], refused_429=run["refused"]))
    for tag, group in [("H", "heavy"), ("P", "chat"), ("T", "short")]:
        rows = [t for t in turns if t["Tag"].startswith(tag)]
        if not rows:
            continue
        wait = [t["Model"] - t["Start"] for t in rows]
        elapsed = [t["Finish"] - t["Start"] for t in rows]
        yield dict(heavy_users=heavy, sessions_each=count, shared=shared,
                   long_tool=args.get("-long", "0"), group=group, turns=len(rows),
                   completed_8s=sum(start <= t["Finish"] < stop for t in rows),
                   wait_p50_ms=percentile(wait, 50), wait_p99_ms=percentile(wait, 99),
                   turn_p50_ms=percentile(elapsed, 50), turn_p99_ms=percentile(elapsed, 99))


def write_csv(stream, rows):
    writer = csv.DictWriter(stream, fieldnames=rows[0], lineterminator="\n")
    writer.writeheader()
    writer.writerows(rows)


if __name__ == "__main__":
    runs = []
    if len(sys.argv) < 2:
        sys.exit("Usage: python3 summarize.py RUN.json [RUN.json ...]")
    rows = [row for name in sys.argv[1:] for row in cohorts(Path(name), runs)]
    with open("cohorts.csv", "x") as output:
        write_csv(output, rows)
    with open("runs.csv", "x") as output:
        write_csv(output, runs)
