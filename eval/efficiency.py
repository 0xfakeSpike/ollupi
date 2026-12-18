#!/usr/bin/env python3
"""Show quality and recorded work per verified pass for each job export or Terminal-Bench progress file."""

import argparse
import json
from pathlib import Path


def trials(report):
    if "trials" in report:
        return report["version"], report["trials"]
    # Archived Terminal-Bench snapshots also list unstarted and excluded tasks.
    runs = [r for r in report["tasks"].values() if r["status"] in ("pass", "fail", "unverified")]
    versions = {r["version"] for r in runs}
    if len(versions) != 1:
        raise ValueError("expected a single evaluated version")
    return versions.pop(), [dict(tested=r["verified"], passed=r["status"] == "pass",
                                 seconds=r.get("agent_seconds"), cost=r) for r in runs]


def summary(report):
    version, runs = trials(report)
    tested = [r for r in runs if r["tested"]]
    passed = sum(r["passed"] for r in tested)
    unverified = [r for r in runs if not r["tested"]]
    tree = any("tree" in (r["cost"] or {}) for r in runs)
    scope = "root + descendants" if tree else "legacy root only"

    def measured(run):
        cost = run["cost"]
        if tree:
            cost = (cost or {}).get("tree")
            if not cost or not cost["complete"]:
                return None
        if not cost or any(cost.get(k) is None for k in ("responses", "calls", "input", "cached", "output")):
            return None
        if cost["responses"] and not cost["input"]:
            return None
        return cost

    def tokens(cost):
        return cost["input"] + cost["output"]

    costs = [measured(r) for r in tested]
    known = [c for c in costs if c]
    lines = [f"{report['model']}  {version}  ({scope})",
             f"passed {passed}/{len(tested)} verified   unverified {len(unverified)}   "
             f"cost coverage {len(known)}/{len(tested)} verified"]
    if unverified:
        other = [c for r in unverified if (c := measured(r))]
        lines.append(f"unverified (separate)   {sum(map(tokens, other)):,} known tokens "
                     f"across {len(other)}/{len(unverified)} attempts")
    if not tested or len(known) != len(tested):
        lines.append("tokens/pass n/a (no verified attempts or incomplete costs)")
        return "\n".join(lines)

    total = sum(map(tokens, costs))
    failed = sum(tokens(c) for r, c in zip(tested, costs) if not r["passed"])
    cached = sum(c["cached"] for c in costs)
    uncached = sum(c["input"] for c in costs) - cached
    output = sum(c["output"] for c in costs)
    responses = sum(c["responses"] for c in costs)
    calls = sum(c["calls"] for c in costs)
    lines.append(f"verified   {total:,} tokens ({uncached:,} uncached input + {cached:,} cached input + "
                 f"{output:,} output)   {failed:,} tokens on failures")
    lines.append(f"recorded   {responses} responses   {calls} tool calls"
                 + (f"   {sum(c['children'] for c in costs)} subagents" if tree else ""))
    if passed:
        seconds = [r["seconds"] for r in tested]
        elapsed = f"{sum(seconds) / passed:,.2f}" if None not in seconds else "n/a"
        lines.append(f"tokens/pass {total / passed:,.1f}   responses/pass {responses / passed:.2f}   "
                     f"calls/pass {calls / passed:.2f}   agent seconds/pass {elapsed}")
    else:
        lines.append("tokens/pass n/a (no passes)")
    return "\n".join(lines)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("files", type=Path, nargs="+")
    for path in parser.parse_args().files:
        try:
            print(path)
            print(summary(json.loads(path.read_text())), end="\n\n")
        except (OSError, KeyError, ValueError, TypeError) as exc:
            parser.error(f"{path}: {exc}")
