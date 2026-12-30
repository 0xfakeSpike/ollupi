# Terminal-Bench 2.1 on GitHub Actions

Open [Terminal-Bench 2.1](https://github.com/ollupi/ollupi/actions/workflows/terminal-bench.yml) and choose **Run workflow** on `main`. Only a manual dispatch starts these jobs. Use a trusted revision. The job runs third-party code in disposable Docker containers on GitHub-hosted x86-64 Linux VMs.

| Mode | Use |
| --- | --- |
| `oracle` (default) | Build Ollupi and its Linux runner, check sandbox startup without a model, then run Harbor's reference solution and verifier. This produces no Ollupi score. |
| `ollupi` | Run the current checkout with the configured OpenAI-compatible model and the same verifier. |

Start with `cancel-async-tasks`. For a compiler environment check, use `fix-ocaml-gc` with `oracle`. For comparison, rerun the same task with `ollupi` after configuring a model. Keep the two sets of results separate.

```sh
gh workflow run terminal-bench.yml --ref main -f mode=oracle -f tasks=cancel-async-tasks
gh workflow run terminal-bench.yml --ref main -f mode=ollupi -f tasks=build-pmars,fix-ocaml-gc
```

The task input accepts comma-separated names from [the 78-task list](tb21-tasks.txt) or `all` for that list. The list matches the local 2.1 batch, which excludes 11 of the 89 tasks. Inspect the task and its network requirements before running it. Start small. Each task consumes a fresh VM and image download. A full run can take days. Use this workflow for Ollupi testing only.

## Connect a model

The default check needs no configuration. For agent trials, configure these under **Settings → Secrets and variables → Actions**. Only trusted maintainers should be able to edit workflows or dispatch runs with access to the model.

| Kind | Name | Value |
| --- | --- | --- |
| Variable | `TB_BASE_URL` | HTTPS API base including `/v1`. No credentials or query string. |
| Variable | `TB_MODEL` | Model ID, default `qwen4`. The default context is 131072 tokens. The shared 2.1 and 4.1 profile for `qwen4-35b-a3b` requests a 1000000-token context and at most 32768 output tokens per generation. Smaller advertised service limits still apply. |
| Secret | `TB_API_KEY` | Optional dedicated, revocable API key for this endpoint. Never put keys in workflow inputs. |

For a private Mac endpoint, one option is [Tailscale Serve](https://tailscale.com/kb/1312/serve) with tailnet-only HTTPS proxying to the local inference server. Keep the server on loopback. Do not publish the Mac or expose the Docker socket. Set `TB_BASE_URL` to the private HTTPS URL including `/v1`. Set variable `TB_TAILSCALE=true` and secrets `TB_TS_CLIENT_ID` and `TB_TS_CLIENT_SECRET` for the [Tailscale action](https://github.com/tailscale/github-action). Restrict this OAuth client to the `tag:ollupi-ci` tag. Allow that tag to reach only the model endpoint on TCP 443. Check for broader existing grants first. Skip the Tailscale settings for an already reachable, authenticated HTTPS endpoint.

Each Ollupi job starts a relay on the Docker bridge. The task receives a random trial token. Only the relay holds the upstream API key. It checks `GET /models` for the requested model and streams serialized `POST /chat/completions` requests. Task processes share a container with the agent and may use its trial token while it is alive. Avoid concurrent local and remote runs against the same Mac for timing comparisons.

## Results and limits

The workflow pins the dataset, sandbox source and Harbor 0.25.0. It uses the container profile, one trial per task, one job at a time, original task timeouts and no Harbor retries. The Actions job limit here is 355 minutes including setup and verification. Long jobs such as `build-pov-ray` can exceed it. A missing result counts as ungraded. Rerun just the affected tasks if needed.

The run summary lists verdicts, passed checks, agent time and exceptions. A verified reward determines the score even after an agent timeout. A graded Ollupi failure is a recorded result. Failed oracle checks, missing grades and orchestration errors fail CI. Each result artifact contains filtered JSON with tool names, timestamps relative to task start, status and exit codes. Model content, shell commands, output, raw Harbor directories and keys are excluded. Artifacts are public in this repository. Trial results expire after 14 days and the build after 7 days.

### Reading a trial's diagnostics

The `diagnostics` object in each 2.1 or 4.1 artifact separates HTTP retries within one generation from new model calls made to recover output. The agent records these metrics for OpenAI-compatible requests when `OLLUPI_REQUEST_METRICS=1`. Both workflows enable this for Ollupi trials.

- `requests` is ordered by request ID, including concurrent subagents. `start_ms` is relative to the evaluation process. `first_chunk_ms` measures time to the first decoded stream chunk, including SDK retries. `duration_ms` includes stream consumption. A request left at `started` has no recorded completion.
- `attempts` contains HTTP status codes in order. Zero means there was no HTTP response. `quota` requires an explicit provider code. A 429 alone records `rate_limit`. A 402 records `payment_required`.
- `max_tokens` records the actual request ceiling. Usage is reported by the provider and missing counts default to zero. Reasoning tokens are a subset of output tokens. The optional `reasoning_effort` dispatch input is forwarded to the OpenAI-compatible endpoint and recorded in filtered trial JSON. The default omits the request field. Ollupi leaves the reasoning token budget to the endpoint on every request, including recovery. Both workflows keep the full ATIF trace inside the private trial directory.
- `cut_reasoning`, `cut_empty`, `cut_tools` and `cut_text` require an explicit length stop. Two consecutive cuts without visible progress stop recovery, including reasoning-only cuts. An interrupted tool batch is discarded.
- `verifier` distinguishes missing, empty and populated CTRF reports. `failed_tests` gives one-based positions and function names matched against the pinned test source. The publisher omits parameters, assertions, raw provider errors and request bodies.
- `sandbox` and `agent_started` distinguish installation and preflight failures from errors during a turn. If a verifier publishes a workflow summary or numbered CTRF reports, `traces` and `last_verifier_round` retain only counts and the highest round number.

## Terminal-Bench 4.1 on GitHub Actions

Use [Terminal-Bench 4.1](https://github.com/ollupi/ollupi/actions/workflows/terminal-bench-4-1.yml) with the [4.1 task list](tb41-tasks.txt). The pinned 4.1.0 workflow runs one trial per job with half the original agent timeout in Ollupi mode. The agent loads available Harbor skill folders from the configured directory inside the container. Container preflight accepts a writable task directory or a writable direct subdirectory without changing ownership or permissions.

The existing local runner, model configuration and jobs directory are independent of dispatches. For local checks run `python3 -B -m unittest discover -s eval` and `go test ./eval/tbproxy`.
