"""The verifier of a probe task: checks the agent's answers and files against /tests/expect.json, and writes the reward."""

import hashlib
import json
import math
import os
import re
import subprocess
import sys
from pathlib import Path


EDITS = ("edit_file", "write_file")


def answers(items):
    last = {}
    for it in items:
        if it["type"] == "agentMessage" and it.get("text"):
            last[it.get("turn", 0)] = it["text"]
    return [last[t] for t in sorted(last)]


def folded(s):
    return re.sub(r"\s+", "", s).lower()


def numbers(text):
    found = []
    for m in re.finditer(r"(\d[\d,]*(?:\.\d+)?)\s*(万|亿)?", text):
        value = float(m.group(1).replace(",", ""))
        found.append(value * {"万": 1e4, "亿": 1e8}.get(m.group(2), 1))
    return found


def same_number(got, expected):
    return type(got) in (int, float) and math.isclose(got, expected, rel_tol=0, abs_tol=1e-7)


def workspace_path(tool, args, workspace):
    # Both the container path and the local sandbox path refer to the fixture.
    # Normalize lexically. Never follow links in an agent-controlled directory.
    path = Path(args.get("path") or ".")
    if tool == "glob":
        path /= args.get("pattern") or "."
    path = Path(os.path.normpath(path))
    if path.is_absolute():
        for root in (workspace or Path.cwd(), Path("/app")):
            if path.is_relative_to(root):
                return path.relative_to(root)
    return path


def run(check, said, items, *, workspace=None):
    kind = check["kind"]
    if kind == "handoffs":
        calls = [it for it in items if it["type"] == "toolCall"]
        launches = [it for it in calls if it["tool"].endswith("-sub-agent")]
        roles = [it["tool"] for it in launches]
        if sorted(roles) != sorted(check["roles"]):
            return False, f"expected {check['roles']}, got {roles}"
        if any(it["status"] != "completed" for it in launches):
            return False, "a launch failed"
        reports = [it for it in items if it["type"] == "agentReport" and it.get("text")]
        if len(reports) != len(launches) or any(it["status"] != "completed" for it in reports):
            return False, "missing or failed child report"
        for call in calls:
            if call["tool"] not in (*EDITS, "read_file", "glob", "grep"):
                continue
            args = json.loads(call.get("arguments") or "{}")
            path = workspace_path(call["tool"], args, workspace)
            for target in check.get("owned", []):
                if path.is_relative_to(target):
                    return False, f"parent repeated work assigned to a child in {target}"
        if check.get("parallel"):
            batches = {it.get("responseId") for it in launches}
            if len(batches) != 1 or not all(batches):
                return False, "expected launches in one response"
        if "after" in check:
            prior = calls[:calls.index(launches[0])]
            if not any(it["tool"] == check["after"] and it["status"] == "completed"
                       and it["responseId"] != launches[0]["responseId"] for it in prior):
                return False, f"expected {check['after']} before delegation"
        return True, ""
    if kind == "entries":
        path = Path(check["path"])
        if path.is_symlink() or not path.is_dir():
            return False, "%s is not a delivery directory" % path
        got = sorted(p.name for p in path.iterdir())
        return got == check["names"], "found %s, expected %s" % (got, check["names"])
    if kind == "numeric-map":
        path = Path(check["path"])
        if path.is_symlink() or not path.is_file():
            return False, "%s is not a regular file" % path
        got = json.loads(path.read_text())
        want = check["value"]
        ok = isinstance(got, dict) and got.keys() == want.keys() and all(same_number(got[k], v) for k, v in want.items())
        return ok, "%s does not match the expected numeric mapping" % path
    if kind == "json-command":
        r = subprocess.run(check["argv"], cwd=check["cwd"], input=json.dumps(check["input"]) + "\n",
                           capture_output=True, text=True, timeout=10)
        if r.returncode:
            return False, "exit %d: %s" % (r.returncode, r.stderr[-500:])
        return same_number(json.loads(r.stdout), check["value"]), "unexpected amount for %s" % check["input"]
    if kind == "exact":
        return said[-1].strip() == check["value"], "expected %r" % check["value"]
    if kind == "any":
        text = folded(said[check.get("turn", -1)])
        return any(folded(n) in text for n in check["of"]), "none of %s" % check["of"]
    if kind == "number":
        want, tol = check["value"], check.get("tolerance", 0.002)
        got = numbers(said[check.get("turn", -1)])
        return any(abs(n - want) <= abs(want) * tol for n in got), "no number within %g%% of %s" % (tol * 100, want)
    if kind == "order":
        text = said[check.get("turn", -1)]
        at = [text.find(n) for n in check["of"]]
        return -1 not in at and at == sorted(at), "not in the order %s" % check["of"]
    if kind == "lines":
        path = Path(check["path"])
        if not path.is_file():
            return False, "%s is missing" % path
        lines = [l for l in path.read_text().splitlines() if re.match(check["match"], l)]
        keys = [re.match(check["match"], l).group(1) for l in lines]
        if keys != check["keys"]:
            return False, "%d matching lines, keys %s, want %s" % (len(lines), keys[:5], check["keys"][:5])
        text = folded(path.read_text())
        missing = [n for n in check.get("contains", []) if folded(n) not in text]
        return not missing, "missing %s" % missing
    if kind == "contains":
        path = Path(check["path"])
        if not path.is_file():
            return False, "%s is missing" % path
        text = folded(path.read_text())
        return any(folded(n) in text for n in check["of"]), "%s has none of %s" % (path, check["of"])
    if kind == "rerun":
        calls = [it for it in items if it["type"] == "toolCall" and it.get("status") == "completed"]
        last = max((i for i, it in enumerate(calls) if it["tool"] in EDITS), default=None)
        if last is None:
            return False, "nothing was edited"
        ran = [it for it in calls[last + 1:] if it["tool"] == "run_command" and re.search(check["pattern"], str(it.get("arguments", "")))]
        return bool(ran), "no command matching %r ran after the last edit" % check["pattern"]
    if kind == "sha256":
        got = hashlib.sha256(Path(check["path"]).read_bytes()).hexdigest()
        return got == check["value"], "%s was changed" % check["path"]
    if kind == "command":
        r = subprocess.run(check["argv"], cwd=check.get("cwd"), capture_output=True, text=True)
        return r.returncode == 0, "exit %d: %s" % (r.returncode, (r.stdout + r.stderr)[-500:])
    raise ValueError("unknown check %s" % kind)


def main():
    local = len(sys.argv) == 3 and sys.argv[1] == "--local"
    source = Path(sys.argv[2]) if local else Path("/tests/expect.json")
    logs = Path("..") if local else Path("/logs")
    items = logs / "agent/ollupi-items.json"
    verifier = logs / "verifier"
    expect = json.loads(source.read_text())
    if local:
        for check in expect["checks"]:
            for key in ("path", "cwd"):
                if key in check:
                    check[key] = str(Path(check[key]).relative_to("/app"))
    data = json.loads(items.read_text()) if items.is_file() else {"items": []}
    said = answers(data["items"])
    results = []
    for i, check in enumerate(expect["checks"]):
        name = "%s[%d] %s" % (expect["name"], i, check["kind"])
        try:
            if check["kind"] == "handoffs" and data.get("turn", {}).get("status") != "completed":
                ok, why = False, "the turn did not complete"
            else:
                ok, why = run(check, said, data["items"])
        except IndexError:
            ok, why = False, "no answer to that message"
        except Exception as e:
            ok, why = False, repr(e)
        print(("PASSED " if ok else "FAILED ") + name + ("" if ok else ": " + why))
        results.append({"name": name, "status": "passed" if ok else "failed"})
    passed = sum(r["status"] == "passed" for r in results)
    print("=== %d passed, %d failed ===" % (passed, len(results) - passed))
    verifier.mkdir(parents=True, exist_ok=True)
    (verifier / "ctrf.json").write_text(json.dumps({"results": {"tool": {"name": "probe"}, "tests": results}}))
    (verifier / "reward.txt").write_text("1\n" if passed == len(results) else "0\n")


if __name__ == "__main__":
    sys.exit(main())
