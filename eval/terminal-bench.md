# Terminal-Bench 2.1 on GitHub Actions

Open [Terminal-Bench 2.1](https://github.com/0xfakeSpike/ollupi/actions/workflows/terminal-bench.yml) and choose **Run workflow** on `main`. Only a manual dispatch starts these jobs. Use a trusted revision. The job runs third-party code in disposable Docker containers on GitHub-hosted x86-64 Linux VMs.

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
| Variable | `TB_MODEL` | Model ID, default `qwen4`. The adapter assumes a 131072-token context. |
| Secret | `TB_API_KEY` | Optional dedicated, revocable API key for this endpoint. Never put keys in workflow inputs. |

For a private Mac endpoint, one option is [Tailscale Serve](https://tailscale.com/kb/1312/serve) with tailnet-only HTTPS proxying to the local inference server. Keep the server on loopback. Do not publish the Mac or expose the Docker socket. Set `TB_BASE_URL` to the private HTTPS URL including `/v1`. Set variable `TB_TAILSCALE=true` and secrets `TB_TS_CLIENT_ID` and `TB_TS_CLIENT_SECRET` for the [Tailscale action](https://github.com/tailscale/github-action). Restrict this OAuth client to the `tag:ollupi-ci` tag. Allow that tag to reach only the model endpoint on TCP 443. Check for broader existing grants first. Skip the Tailscale settings for an already reachable, authenticated HTTPS endpoint.

Each Ollupi job starts a relay on the Docker bridge. The task receives a random trial token. Only the relay holds the upstream API key. It checks `GET /models` for the requested model and streams serialized `POST /chat/completions` requests. Task processes share a container with the agent and may use its trial token while it is alive. Avoid concurrent local and remote runs against the same Mac for timing comparisons.

## Results and limits

The workflow pins the dataset, sandbox source and Harbor 0.25.0. It uses the container profile, one trial per task, one job at a time, original task timeouts and no Harbor retries. The Actions job limit here is 355 minutes including setup and verification. Long jobs such as `build-pov-ray` can exceed it. A missing result counts as ungraded. Rerun just the affected tasks if needed.

The run summary lists verdicts, passed checks, agent time and exceptions. A verified reward determines the score even after an agent timeout. A graded Ollupi failure is a recorded result. Failed oracle checks, missing grades and orchestration errors fail CI. Each result artifact contains filtered JSON with tool names, timestamps relative to task start, status and exit codes. Model content, shell commands, output, raw Harbor directories and keys are excluded. Artifacts are public in this repository. Trial results expire after 14 days and the build after 7 days.

The existing local runner, model configuration and jobs directory are independent of dispatches. For local checks run `python3 -B -m unittest discover -s eval` and `go test ./eval/tbproxy`.
