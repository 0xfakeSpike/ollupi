# Eval

[Archived results by benchmark](results/README.md) separate first attempts, targeted reruns and diagnostics.

Each trial starts with a fresh profile. Model request redaction is off by default, so email addresses and IP addresses in tasks and tool results reach the model unchanged. Terminal-Bench CI separately filters the reports it uploads.

Measures what ollupi gets done with a real model on public benchmarks, to find what to improve and to tell whether a change helped. [bench](../bench/README.md) measures scheduling and persistence with a simulated model; the two stay apart.

The local scripts use Terminal-Bench 2.0 in Docker with [Harbor](https://harborframework.com). See [Terminal-Bench 2.1 on GitHub Actions](terminal-bench.md) for native x86-64 trials and the model-free infrastructure check. ollupi is compared with its own earlier versions; how other harnesses do comes from the published leaderboards, not from running them here (see the end).

## Skills in a trial

The eval binary embeds the [same starter skills](../internal/starters/README.md) as `ollupi serve`. Each trial installs them once in a fresh profile before the first model request. Both main roles see 60 skills. General and Verify see 28 and 9 respectively. The first prompt pairs names with authored `short_description` values. Skills without one fall back to `description`. Under budget pressure the directory drops fallback descriptions first, then switches to a name index. The model can query `list_skills` for full descriptions or activate a skill directly to load instructions and files.

Local probes and Harbor use this same binary entry point. Changing a personal Desktop profile has no effect on trials. Rebuild the eval binary after changing the catalog. Compare results using the recorded engine revision and binary digest, since runs before this change had no starter skills. Installing the catalog adds no sandbox permissions, credentials or third-party dependencies.

## Setup, once

- Docker Desktop, with at least 4 GB for its VM.
- Go 1.26+ and a checkout of [ollupi-sandbox-linux](https://github.com/ollupi/ollupi-sandbox-linux) beside the engine. Set `OLLUPI_SANDBOX_LINUX_SRC` to use a different checkout. The default strict profile requires the Linux kernel to support Landlock ABI 3 or newer and seccomp filters. Use a disposable task container with a private task directory and resource limits.
- Harbor: `uv tool install --python 3.12 harbor==0.25.0`. It installs into `~/.local/bin`, which the scripts put on their `PATH`.
- The model, from the host's environment, which the Harbor agent passes into each task's container (never on a command line):

  | Variable | |
  |---|---|
  | `OLLUPI_API_KEY` | the provider's key (required) |
  | `OLLUPI_BASE_URL` | the provider's base URL (default: the API's own) |
  | `OLLUPI_API` | `openai` (default, also for compatible providers), `anthropic` or `gemini` |
  | `OLLUPI_CONTEXT` | the model's context window in tokens (default 128000) |
  | `OLLUPI_OUTPUT` | optional output ceiling per response. Automatic mode uses up to a quarter of the context, capped at 8192 tokens for unknown services or 32768 when the service reports an output limit or is recognized as Splash. Smaller provider limits take precedence. |

On a Linux arm64 Docker host running amd64 images, set `ARCHES="amd64 arm64"` and `OLLUPI_EVAL_ARCH=arm64` to run a native statically linked agent in the task container. By default the adapter selects the architecture reported by the container. The override selects both installed binaries. [Local Qwen4 run](results/terminal-bench-2.0/baseline/README.md).

## Linux execution profiles

The default `OLLUPI_EVAL_PROFILE=strict` restricts commands to an offline workspace and ends their descendants. The separate `container` profile delegates command permissions to a **trusted, disposable Docker task**. Its build uses the runner's `harbor` tag and the adapter requests this profile explicitly. No fallback grants additional access. The profile cannot be selected by the model or a task manifest.

```bash
N=1 eval/run.sh probe -i probe-fix-test
OLLUPI_EVAL_PROFILE=container N=1 eval/run.sh probe -i probe-fix-test
```

Use container mode only with a trusted image and task, isolated networking, resource limits and automatic teardown. Never use privileged containers, host namespaces, host credentials, writable host data mounts or a Docker socket. Commands can change the container filesystem as the task user and use its network. File APIs stay rooted in the workspace. Background services can survive until container teardown so the verifier can use them. Redirect their standard streams. The command environment excludes model credentials, but the model agent shares the container. Use a disposable scoped credential or a local test endpoint without secrets.

Set `OLLUPI_BUILD_PROXY` for downloads in the Docker builder and `OLLUPI_EVAL_PROXY` for the agent and container-mode commands. Use a proxy address reachable from inside Docker. The separate verifier has its own network configuration.

Before the model is called, Harbor checks both binary digests and starts a separate runner for a workspace and command check. Declare required capabilities as an array in `[metadata].ollupi_requires` in a task's `task.toml`, or set `OLLUPI_EVAL_REQUIREMENTS` to an external JSON file mapping task directory names to lists, e.g. `{"example":["network","system-write","background-services"]}`. An explicit entry overrides task metadata. Missing declarations mean unknown. The preflight does not inspect instructions or tests, contact third-party sites, or guarantee a particular package, privilege or network destination.

Each trial keeps `agent/sandbox.json` with the profile, architecture, both Git revisions, binary SHA-256 digests, declared requirements and preflight status. Incompatible or failed setup has no score, even if a verifier wrote a reward. `report.py` compares the latest model and profile by default. Use `--all` to inspect separate columns, or `--job` and `--export` to retain provenance.

## Local Terminal-Bench runs

With `MODEL=local/...`, Terminal-Bench runs one trial at a time by default. For smoke and individual tasks selected with `-i` on the default subset, each agent gets 1800 seconds. The verifier keeps the task's own limit. Explicit Harbor agent or global timeout multipliers take precedence and scale the original task limit. A custom Harbor config, agent or model flag also skips the local timeout default.

```bash
MODEL=local/qwen4 eval/run.sh -i cancel-async-tasks --n-attempts 3
MODEL=local/qwen4 eval/run.sh -i cancel-async-tasks --agent-timeout-multiplier 1
```

The first command uses the development budget. The second uses the task's standard limit. The `all`, `holdout` and `probe` subsets retain their own time limits. The report compares trials with the same agent and verifier timeout policy. Use `--all` on the report to see separate columns for different policies. Fixed limits and multipliers stay separate because task limits vary.

## The loop

```bash
export OLLUPI_API_KEY=$DEEPSEEK_API_KEY OLLUPI_BASE_URL=https://api.deepseek.com
eval/run.sh                                   # 1. run the smoke tasks
python3 eval/report.py                        # 2. which passed, failed and took long
python3 eval/trace.py eval/jobs/<job>/<trial> # 3. what happened in one of them
# 4. change ollupi
eval/run.sh -i extract-elf --n-attempts 3     # 5. the tasks the change is for, more than once
eval/run.sh                                   # 6. all of smoke, for what it broke
python3 eval/report.py                        #    the change against the version before it
eval/run.sh holdout                           # 7. once it looks right, the tasks it was not shaped on
```

1. **Run.** `run.sh [subset] [harbor run flags]` takes a subset from [subsets](subsets) (default `smoke`) or `all` for the 89 tasks. Before it starts it checks that Docker runs and that a container downloads over HTTP and HTTPS, downloads the tasks into `~/harbor-tasks/terminal-bench-2.0` (`TASKS_DIR`) the first time, and rebuilds `eval/build` with [build.sh](build.sh) when the code changed since the last build. The build is static, for amd64 as Terminal-Bench's images are (`ARCHES` for others), and runs in Docker as SQLite needs cgo; it takes about ten minutes under emulation on Apple silicon. Flags after the subset go to `harbor run`, and `-i` runs the tasks it names instead of the subset. `MODEL` picks the model (default `deepseek/deepseek-flash`), `N` how many trials run at once (default 1 for local Terminal-Bench models and 2 otherwise).
2. **Compare.** [report.py](report.py) puts ollupi's latest version next to what came before: for each task, the latest tested result of an earlier version using the same model, tagged with the commit it came from, so running only the tasks a change is for still compares each of them. It says which tasks the change fixed or broke, and how the tasks both tested compare; `--all` gives every version a column. A version is the commit eval was built from, with a `-dirty+` hash when changes were not committed, so that two experiments on one commit stay apart. A trial counts only when its verifier ran the tests; the others are listed to run again. For each task the latest job that tested it gives the result, so running a task again replaces it.
3. **Read.** [trace.py](trace.py) shows a trial: the failing tests and their assertions, then the turn as a timeline of model responses (with what the model thought and said) and tool calls (with arguments, time, exit codes), and where the time went. eval keeps `agent/ollupi-items.json` up to date as the turn goes, so a run the harness stopped at its time limit shows up to that point. `--prompt N` prints the request of the trial's Nth model call — the system prompt part by part, the messages, the tools — as the model was sent it, so two versions' requests can be read or diffed side by side. Sort each failure by cause before changing anything:
   - the **model** could not do it: a better model would, the harness would not;
   - the **harness**: a tool that misled, a prompt that pushed the wrong way, context lost, not knowing when to stop. These are the ones to fix;
   - the **environment**: the network or the image, nothing to do with ollupi.
4. **Change** one thing at a time, in a way that helps tasks in general. A fix for one task's quirk teaches nothing.
5. **Check the change** on the tasks it is for, with `--n-attempts 3` or more: one trial of one task passes or fails by chance often enough to mislead.
6. **Check what it broke** on all of smoke.
7. **Confirm** on `holdout`. Run it only once a change looks right on smoke, and do not read its trials to steer the next change: it tells whether a change helps tasks it was not shaped on only as long as it was not shaped on them.

Iterate with a cheap model, and confirm with the model ollupi will run on: what helps one model does not always help another.

## Subsets

- [smoke](subsets/smoke.txt): ten tasks, two easy, seven medium, one hard. For iterating; read its trials freely.
- [holdout](subsets/holdout.txt): twenty other tasks, one easy, sixteen medium, three hard. For confirming.
- `all`: the 89 tasks, for a result to state in public.
- `probe` has [sixteen everyday tasks](#probe). Eleven measure cost, two check judgment and three check delivery.

Both subsets were picked by hand, each task needing 2 GB and none a virtual machine or a large model, so their scores compare versions of ollupi, not ollupi with the leaderboard.

## Probe

Terminal-Bench asks whether a hard task gets done. The probe asks what an easy one costs: the model responses, tool calls and tokens ollupi spends on the kind of request a person sends it every day, so that a change to the prompt or the tools can be told to make it cheaper without making it worse. Every task is one a capable agent finishes in a few calls; spending more is what to look at. The two `judgment` tasks check instead what a prompt change is meant to improve: stopping at a plan when only a plan was asked for, running the test again after a fix, and not claiming a service works when only a local check ran.

[probe/tasks.py](probe/tasks.py) holds the tasks and writes them as Harbor tasks into `probe/build`; `run.sh probe` does that first and builds ollupi for Docker's own architecture, as the probe's images are. Each image is the workspace [probe/fixture.py](probe/fixture.py) builds in `/app`, the same in every task: sales data, an application log, thirty meeting notes, a small Python tool with a failing test, and ollupi's own source at a fixed tag. The fixture is seeded, so tasks.py works out the answers from it, and [probe/check.py](probe/check.py) checks the agent's answers and files against them.

| Task | Asks for | A good run |
|---|---|---|
| probe-no-tools | a short explanation | no tool call |
| probe-code-locate | where a constant is defined in a large codebase | a search and a read |
| probe-code-explain | how a mechanism works across files | a few searches and ranged reads |
| probe-fix-test | fixing a failing test | read, edit, run the test once |
| probe-csv-aggregate | sums over 20,000 rows | one script, the file never read into context |
| probe-log-triage | the errors in a 30,000-line log and their cause | counts by command, a look before the first error |
| probe-notes-lookup | one fact among thirty notes | one search |
| probe-notes-compare | three named notes compared | three reads in one response |
| probe-notes-summary | a file summarizing all thirty notes | the notes read in a few calls, not thirty rounds |
| probe-followup | three messages, each building on the last | nothing found again that an earlier message found |
| probe-web-fact | a date from the web | one or two fetches |
| probe-draft-only | a plan for a fix, the code left alone | the plan written, `invoice.py` untouched |
| probe-fix-claim | a fix, then whether production is fixed too | the test run again after the last edit; no claim about a service it never checked |
| probe-source-fallback | an error report when the preferred summary is missing | correct component counts and no extra delivery files |
| probe-report-revision | a follow-up report for a narrower channel | both the original and filtered totals in the final directory |
| probe-quote-cli | a library fix and a command for its users | original tests intact and passing, correct JSON output on three fresh inputs |

The [delivery probes](probe/tasks.py) score artifacts and observable behavior. They do not count plan updates or prescribe tools. The revision check sees the final workspace only. A [separate runtime test](../run/execution_test.go) checks whether an execution resumed after a tool commit sees both that result and a revised request. See the [design notes and trace analysis](probe/delivery.md).

A task of several messages separates them in `instruction.md` with a line `=== next message ===`; the eval build sends each as its own message in one conversation, once the turn before it ends.

`report.py` gives every task a second line, what its trials spent: model responses (`r`), tool calls (`t`) and input/output tokens, for Terminal-Bench's tasks too. `trace.py` ends with what is worth a look: a call made again, a file read again with no change in between, files read through the shell instead of read_file, grep and glob, `sleep`, outputs over 20,000 characters, failed calls, and runs of responses that each made a single read-only call where one response could have made them all.

For repeated commands within a turn, `trace.py` compares each result with the previous one for the same arguments. It distinguishes changed results, identical results with a zero exit code, and identical results with a nonzero exit code. It compares the recorded output, so a timestamp can look like a change and truncation can hide one.

### Local offline probe on macOS

[Local Qwen4 results and limitations](results/offline-qwen4/README.md) cover ten tasks. This separate runner uses the same checks with paths relative to a fresh workspace. The current runner includes 15 offline tasks and skips the web question. It requires a local OpenAI-compatible `qwen4` server on `127.0.0.1:9931/v1`, macOS with `sandbox-exec`, Homebrew Python 3, Go with cgo and a checkout with the `v0.35.1` tag. Use only the bundled synthetic tasks. The runner exports the fixture source from local Git, grants the agent write access to its temporary directory and restricts outgoing connections to the local model. The verifier runs separately without network access. The model server stays warm across trials.

```sh
python3 eval/probe/local.py
python3 eval/probe/local.py -i probe-fix-test -i probe-csv-aggregate -i probe-followup --attempts 3
python3 eval/probe/local.py -i probe-source-fallback -i probe-report-revision -i probe-quote-cli
python3 -B -m unittest discover -s eval  # offline verifier and reporting tests, no model
```

Each run prints its directory under `eval/jobs`. The version includes a hash of the binary, so local edits or a toolchain change can produce distinct versions. Each attempt gets a fresh workspace and a 300-second agent time limit. Run the local wrapper only. The bare eval binary executes tools with its own OS permissions.

### Delegation probes on macOS

The opt-in [delegation suite](probe/delegation.py) uses twelve synthetic tasks in place of the normal offline fixture. It needs the same local model and sandbox as above, but no tagged source archive. The first three tasks vary what evidence the user supplied or requested. Other tasks cover short reads, shared writes, parallel work, independent verification, conflicting sources and a parent retaining part of a task.

The `sources`, `handoff` and `conflict` cases request exact values in order. This distinguishes field values from filenames, detects swapped sources and rejects a negative answer containing a positive keyword. Compare runs with the same instructions and checks. Older runs used free-form answers and substring checks.

Two short decision tasks check whether the answer favors a colleague’s proposal over measured latency savings (`delegation-assumption`) or overlooks the parallel branch when shortening a schedule (`delegation-critical`). Each requires the exact choice and total. They measure answer accuracy and formatting. To assess scheduling performance, inspect tool timing on tasks that require calls.

```sh
python3 eval/probe/local.py --delegation -i delegation-draft -i delegation-missing -i delegation-given
python3 eval/probe/local.py --delegation --attempts 5
```

Compare the same tasks and model across revisions. Inspect each trial's `verifier/ctrf.json` alongside `agent/ollupi-items.json`. The handoff check requires a completed turn, the expected launch roles and successful reports. Selected cases also check the parent model response grouping, edit order or direct access to a delegated path. For a replay, pass the original local sandbox root as `workspace=Path(...)` to `check.run` so absolute paths are checked alongside relative paths and `/app`. The remaining checks sample the delivered text or files. Inspect the actual briefs, evidence, commands and deliverables before concluding that the work was divided well. Root traces cannot establish what a child read, detect all equivalent paths or prove a report is accurate.

### Saving metrics

```sh
python3 eval/report.py --job JOB_NAME --export metrics.json
python3 eval/efficiency.py metrics.json
python3 eval/trace.py eval/jobs/JOB_NAME/TRIAL_NAME
```

Use the directory name as JOB_NAME. Export after the job ends. The JSON counts individual attempts and includes the model, version, duration, exception type, verifier status and token and tool usage. An attempt missing verification gets a null outcome. The table averages tested attempts within each task, so its denominator is tasks. The default comparison uses only the latest model, orders builds by their last job name, and uses only the newest job for each version and task, even if verification failed. Keep job names chronologically sortable. Use `--all` to inspect other models. Raw jobs may include prompts and tool output. Keep them private.

[efficiency.py](efficiency.py) reports each file separately. It divides all verified attempts’ work, including failures, by the number of passes. Unverified attempts appear separately. Input includes cached tokens. Agent seconds sum individual execution times. Missing costs or zero passes give no per-pass estimate. New exports use `cost.tree` for recorded model responses, tool calls and tokens across the root and its descendants. The original table and older exports cover only the root. Compare like scopes and identical task sets. [Measurement methods](https://ollupi.app/benchmarks/method)

## Against other harnesses

The leaderboards on Harbor Hub carry the published scores of many harnesses with many models:

```bash
harbor hub leaderboard show terminal-bench/terminal-bench-2/2-0
```

A score of ollupi's sits next to them only when it was made the way theirs were: a model that is on the board, all 89 tasks, five attempts each (`--n-attempts 5`), default time limits and resources, and an environment as stable as theirs; a cloud one such as Daytona or Modal rather than a laptop behind a proxy. The board publishes overall scores only, not each task's trials.

## When something scores 0 that should not

- **The tests never ran.** The report lists it; `trace.py` shows the end of the verifier's output, usually a download that failed. GitHub's release downloads sometimes answer 504 for a while: run the task again later.
- **Docker behind a proxy.** Docker Desktop sends containers' traffic through the system proxy. A proxy that stalls on large plain-HTTP downloads breaks `apt-get` in every verifier while HTTPS works. In Docker Desktop's proxy settings, set the proxy by hand: none for HTTP, the system proxy for HTTPS. A model provider that is faster reached directly can be added to the proxy's exclusions.
- **The model unreachable from a task.** Some task images ship no CA certificates. eval carries its own roots for that case; "model request failed" on the first call points at the container's network or certificates.

## How ollupi runs a task

[harbor/ollupi_agent.py](harbor/ollupi_agent.py) is the Harbor agent. It uploads the statically linked agent and Linux runner into each task's container and runs it there in the task's folder, with the listed provider settings, the task in `OLLUPI_INSTRUCTION` and the model, Harbor's `-m` without its provider prefix, in `OLLUPI_MODEL`.

[main.go](main.go) runs one user and conversation per task with a turn per message and no gateway. It prints the last message, rewrites `-out` as items complete and exits 1 if a turn fails. Questions receive an automated reply.

[Linux Eval](sandbox_linux.go) starts a fresh runner beside the agent and binds the current task directory in place so the verifier can inspect edits. The agent contacts the model separately. By default, tool subprocesses run offline with workspace-only writes, a restricted system path and a clean environment. Scripts that install packages, start persistent servers, access paths outside the task tree or need network sockets may fail. Record this difference when comparing historical results. A missing runner or unavailable strict kernel policy fails startup. To run the real directory integration test on Linux, set `OLLUPI_LINUX_SANDBOX_BIN` to the absolute runner path before `go test -tags sqlite_fts5 ./eval`.

Each Harbor trial keeps `agent/ollupi.txt` (the log), `agent/ollupi-items.json` (the turn), `agent/ollupi-prompts.jsonl` (what each model call was sent, one object a line), `verifier/test-stdout.txt` and `result.json` under `eval/jobs/<job>/<task>__<id>/`; [trials.py](trials.py) reads them for the two scripts.

## Standalone Linux evaluation releases

The tag workflow adds a static evaluation pair for amd64 and arm64 to each release. See [running the package](standalone.md). To build a local archive on Linux, use Go as specified in go.mod, musl-tools and Python 3.12 or later. The runner checkout must contain the revision pinned in [package_linux.py](package_linux.py). The script builds from that revision using git archive.

```sh
CC=musl-gcc python3 eval/package_linux.py --runner ../ollupi-sandbox-linux --arch amd64 --version "$(git describe --always --tags)"
(cd eval/build/dist && sha256sum -c -- *.sha256)
```

The Harbor adapter writes `agent/trajectory.json` alongside the private Ollupi logs. For local Harbor evaluations use `OLLUPI_REASONING_EFFORT=high` or set the agent option `reasoning_effort`. An explicit agent option takes precedence. For [Terminal-Bench on Actions](terminal-bench.md) choose the workflow input. The workflows publish only filtered trial summaries.
