#!/usr/bin/env python3
"""Show what ollupi did in one trial, and what the tests said of it; see eval/README.md.

    python3 eval/trace.py <trial folder> [--full] [--prompt N]

--prompt N prints the request of the trial's Nth model call, as the model was
sent it, so that two versions' requests can be read side by side.
"""

import argparse
import json
import re
from collections import defaultdict
from pathlib import Path

from trials import Trial, command_repeats, tool_output, when


def clipper(full):
    """Shortens a text to one line of n characters, unless every text is to be printed whole."""

    def clip(s, n=150):
        if full:
            return s
        line = " ".join(str(s).split())
        return line if len(line) <= n else line[:n] + "…"

    return clip


def show_tests(stdout, tested, clip):
    """The verifier's summary line and failing assertions, or the end of its output when the tests never ran."""
    if not stdout.is_file():
        return
    lines = stdout.read_text(errors="replace").splitlines()
    summary = [l for l in lines if re.match(r"^=+ .*(passed|failed|error).* =+$", l)]
    failures = [l for l in lines if l.startswith(("FAILED ", "ERROR ")) or re.match(r"^E\s+\S", l)]
    if summary:
        print("tests: " + summary[-1].strip("= "))
    for l in failures[:12]:
        print("  " + clip(l, 200))
    if not tested:
        print("  the tests never ran; the end of verifier/test-stdout.txt:")
        for l in lines[-5:]:
            print("  " + clip(l, 200))


def answered(items):
    """When each model response was done: at its first tool call, or else at the end of its text."""
    calls, texts = defaultdict(list), defaultdict(list)
    for it in items:
        rid = it.get("responseId")
        if rid and it["type"] == "toolCall" and it.get("startedAt"):
            calls[rid].append(when(it["startedAt"]))
        elif rid and it["type"] != "toolCall" and it.get("completedAt"):
            texts[rid].append(when(it["completedAt"]))
    return {rid: min(calls[rid]) if calls[rid] else max(texts[rid]) for rid in calls.keys() | texts.keys()}


def output_size(it):
    output = tool_output(it)
    if isinstance(output, dict) and "exit_code" in output:
        return f" exit {output['exit_code']}, {len(output.get('stdout') or '') + len(output.get('stderr') or '')} chars"
    return "" if output is None else f" {len(json.dumps(output))} chars"


def show_turn(turn, items, clip):
    """The turn as a timeline of model responses and tool calls, then where its time went."""
    t0 = when(turn.get("startedAt") or turn.get("createdAt"))

    def at(s):
        if not s:
            return "  ?  "
        secs = (when(s) - t0).total_seconds()
        return f"{int(secs // 60):02d}:{int(secs % 60):02d}"

    print(f"\nturn {turn.get('status')}, {len(items)} items")
    print("task: " + clip(turn.get("input") or items[0].get("text", ""), 300))
    print()

    done = answered(items)
    model_secs, responses, asked, response = 0.0, 0, t0, None
    tools = defaultdict(lambda: [0, 0.0])
    compactions, peak, budget = 0, 0, 0
    for it in items:
        start, end, kind = when(it.get("startedAt")), when(it.get("completedAt")), it["type"]
        if it.get("responseId") and it["responseId"] != response:
            response = it["responseId"]
            responses += 1
            finished = done.get(response)
            wait = max((finished - asked).total_seconds(), 0) if finished and asked else 0
            model_secs += wait
            print(f"{at(it.get('startedAt'))}  model   {wait:5.1f}s")
            asked = finished or asked
        stats = it.get("contextStats") or {}
        if stats:
            peak = max(peak, stats.get("calibratedTokens") or stats.get("estimatedTokens") or 0)
            budget = stats.get("budgetTokens") or budget
        if kind == "userMessage" and it.get("turn"):
            print(f"{at(it.get('startedAt'))}  user    {clip(it.get('text', ''))}")
        elif kind in ("reasoning", "agentMessage"):
            print(f"         {'thinks' if kind == 'reasoning' else 'says':8}{clip(it.get('text', ''))}")
        elif kind == "toolCall":
            secs = (end - start).total_seconds() if start and end else 0
            tools[it["tool"]][0] += 1
            tools[it["tool"]][1] += secs
            status = "" if it.get("status") == "completed" else f" [{it.get('status')}]"
            print(f"{at(it.get('startedAt'))}  tool    {secs:5.1f}s  {it['tool']}{status}{output_size(it)}  "
                  f"{clip(it.get('arguments', ''), 120)}")
            if it.get("error"):
                print(f"         error   {clip(it['error'])}")
        elif kind == "contextCompaction":
            compactions += 1
            print(f"{at(it.get('startedAt'))}  context compacted")
        elif kind == "error":
            print(f"{at(it.get('startedAt'))}  error   {clip(it.get('error') or it.get('text', ''))}")
        if end and kind in ("toolCall", "userMessage", "contextCompaction"):
            asked = max(asked, end) if asked else end

    last = items[-1] if items else {}
    total = (when(last.get("completedAt") or last.get("startedAt")) - t0).total_seconds() if items else 0
    calls = sum(n for n, _ in tools.values())
    print(f"\n{total / 60:.1f} minutes: {model_secs / 60:.1f} waiting on the model ({responses} responses), "
          f"{sum(s for _, s in tools.values()) / 60:.1f} in tools ({calls} calls)")
    for tool, (n, secs) in sorted(tools.items(), key=lambda kv: -kv[1][0]):
        print(f"  {tool:16} {n:3} calls  {secs:6.1f}s")
    if budget:
        print(f"context: peak {peak} of {budget} tokens" + (f", compacted {compactions} times" if compactions else ""))


SHELL_READERS = {"cat", "head", "tail", "sed", "grep", "rg", "find", "ls", "less", "more"}
READ_ONLY = {"read_file", "grep", "glob", "web_fetch", "read_tool_output"}
LARGE_OUTPUT = 20_000


def command_words(arguments):
    """The programs a run_command call starts, looking inside sh -c and its pipes and sequences."""
    try:
        args = json.loads(arguments or "{}")
    except json.JSONDecodeError:
        return []
    argv = [args.get("program", "")] + list(args.get("args") or [])
    if argv[0] in ("sh", "bash", "zsh") and len(argv) > 2 and argv[1] in ("-c", "-lc"):
        return [part.split()[0] for part in re.split(r"&&|\|\||;|\|", argv[2]) if part.split()]
    return [argv[0]]


def show_waste(items, clip):
    """Calls that likely spent a model round or context for nothing: the patterns worth a look first."""
    found = []
    seen, read_at, responses = {}, {}, []
    calls = [it for it in items if it["type"] == "toolCall"]
    repeats = {n: (previous, kind) for n, previous, kind in command_repeats(calls)}
    for n, it in enumerate(calls, 1):
        tool, arguments = it["tool"], it.get("arguments", "")
        key = (it.get("turn", 0), tool, arguments)
        if n in repeats:
            previous, kind = repeats[n]
            found.append((kind, f"call {n} repeats command {previous}: {clip(arguments, 100)}"))
        elif key in seen and tool not in ("read_file", "run_command"):
            found.append(("repeated", f"call {n} is call {seen[key]} again: {tool} {clip(arguments, 100)}"))
        seen.setdefault(key, n)
        try:
            args = json.loads(arguments or "{}")
        except json.JSONDecodeError:
            args = {}
        path = args.get("path") or args.get("file_path")
        if tool in ("edit_file", "write_file") and path:
            read_at.pop(path, None)
        elif tool == "read_file" and path:
            if path in read_at:
                found.append(("read again", f"{path} with no change in between"))
            read_at[path] = True
        if tool == "run_command":
            words = command_words(arguments)
            readers = [w for w in words if w in SHELL_READERS]
            if readers:
                found.append(("shell read", f"{'/'.join(readers)}: {clip(arguments, 100)}"))
            if "sleep" in words:
                found.append(("sleep", clip(arguments, 100)))
        output = tool_output(it)
        size = len(json.dumps(output)) if output is not None else 0
        if size > LARGE_OUTPUT:
            found.append(("large output", f"{tool} returned {size} chars: {clip(arguments, 80)}"))
        if it.get("status") != "completed":
            found.append(("failed", f"{tool}: {clip(it.get('error') or arguments, 100)}"))
        rid = it.get("responseId")
        if responses and responses[-1][0] == rid:
            responses[-1][1].append(tool)
        else:
            responses.append((rid, [tool]))
    run = 0
    for _, tools in responses + [(None, [])]:
        if len(tools) == 1 and tools[0] in READ_ONLY:
            run += 1
            continue
        if run >= 3:
            found.append(("one read a response", f"{run} responses in a row each made a single read-only call"))
        run = 0
    if not found:
        return
    print("\nworth a look:")
    for kind, detail in found:
        print(f"  {kind:20} {detail}")


def show_prompt(trial, n, clip):
    """The request of one model call: its system prompt by part, its messages, its tools."""
    path = trial / "agent" / "ollupi-prompts.jsonl"
    if not path.is_file():
        print(f"\nno {path.name}: this trial kept no record of what the model was sent")
        return
    calls = [json.loads(line) for line in path.read_text().splitlines() if line.strip()]
    if not 1 <= n <= len(calls):
        print(f"\ncall {n} of {len(calls)}: this trial has no such call")
        return
    p = calls[n - 1]
    print(f"\ncall {n} of {len(calls)} · turn {p.get('turn', '?')} · {p.get('tokens', 0)} tokens")
    print("system:")
    for i, part in enumerate(p.get("system") or [], 1):
        print(f"  [{i}] {clip(part, 400)}")
    print("messages:")
    for i, raw in enumerate(p.get("messages") or [], 1):
        try:
            m = json.loads(raw)
        except json.JSONDecodeError:
            print(f"  [{i}] {clip(raw, 400)}")
            continue
        print(f"  [{i}] {m.get('role', '?')}: {clip(m.get('content') or '', 400)}")
        for call in m.get("toolCalls") or []:
            print(f"        → {call.get('name', '?')} {clip(call.get('arguments') or '', 200)}")
    tools = p.get("tools") or ""
    print("tools: " + (clip(tools, 400) if tools else "none"))


def main():
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument("trial", type=Path, help="eval/jobs/<job>/<task>__<id>")
    p.add_argument("--full", action="store_true", help="print texts and arguments whole")
    p.add_argument("--prompt", type=int, metavar="N", help="print the request of the Nth model call")
    a = p.parse_args()
    clip = clipper(a.full)

    trial = Trial.read(a.trial)
    print(f"{trial.task} · {trial.version} · {trial.model}")
    outcome = ("passed" if trial.passed else "failed") if trial.tested else "not tested"
    print(f"outcome: {outcome}" + (f", {trial.exception}" if trial.exception else ""))
    show_tests(a.trial / "verifier" / "test-stdout.txt", trial.tested, clip)

    items = a.trial / "agent" / "ollupi-items.json"
    if not items.is_file():
        print(f"\nno {items.name}: the agent did not start")
        log = a.trial / "agent" / "ollupi.txt"
        if log.is_file():
            print("the end of agent/ollupi.txt:")
            for line in log.read_text(errors="replace").splitlines()[-15:]:
                print("  " + clip(line, 200))
        return
    data = json.loads(items.read_text())
    show_turn(data["turn"], data["items"], clip)
    show_waste(data["items"], clip)
    if a.prompt:
        show_prompt(a.trial, a.prompt, clip)


if __name__ == "__main__":
    main()
