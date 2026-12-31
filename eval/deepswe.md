# DeepSWE v1.1 on GitHub Actions

The [manual workflow](../.github/workflows/deepswe.yml) builds the dispatched `main` commit once and runs one task per disposable Ubuntu x64 VM. Jobs run serially. The [frozen list](deepswe-lite.json) contains the 50 DeepSWE tasks from [Harness Leaderboard community-light 2026-12-18b](https://huggingface.co/spaces/harness-hub/harness-leaderboard/blob/fb89b1863c12c87f35aa0ec39380053fa7848b70/hlb/data/community_light.json). The [Lite model list](https://huggingface.co/spaces/harness-hub/harness-leaderboard/blob/fb89b1863c12c87f35aa0ec39380053fa7848b70/hlb/data/community_lite.json) names three setups.

| Mode | What runs | Configuration |
| --- | --- | --- |
| `probe` (default) | Sandbox startup, Git identity, offline relay and a fresh verifier with an empty patch. A zero reward is expected and produces no score. | No model or credentials |
| `tb` | The same OpenAI-compatible endpoint as [Terminal-Bench 2.1](terminal-bench.md). The configured runner must be able to reach the HTTPS endpoint directly. | Actions variables `TB_MODEL`, `TB_BASE_URL` and secret `TB_API_KEY` |
| `deepseek` | DeepSeek-V4.1-Flash, low effort, CoreWeave | Actions secret `HF_TOKEN` |
| `glm` | GLM-5.3-Flash, low effort, Baseten | Actions secret `HF_TOKEN` |
| `inkling` | Inkling-2-Mini, max effort, DeepInfra | Actions secret `HF_TOKEN` |

Use a scoped token with permission to make calls to Inference Providers. Any inference mode can incur provider charges. Only trusted maintainers should edit and dispatch the workflow. The runner holds the upstream key. The offline agent sees a trial key and a socket connected only to its model relay. Agent processes can use this relay for the duration of the trial.

## First run

After publishing the workflow on `main`, start the default probe. Check the job summary before running an inference job.

```sh
gh workflow run deepswe.yml --ref main -f mode=probe -f tasks=ofetch-per-origin-circuit-breaker
```

For a one-task model check, change the mode to `tb` or one of the HF modes. Use `tasks=all` for a new 50-task batch, or a comma-separated list of distinct task names to select a subset. Each dispatch is independent. A full batch repeats any earlier smoke task. To keep one attempt per task across runs, select only the remaining tasks and combine results for the same revision and model.

```sh
gh workflow run deepswe.yml --ref main -f mode=tb -f tasks=all
```

Use the three HF modes in separate dispatches on the same commit for a Lite comparison, waiting for each batch to finish. Average their complete 50-task pass rates. Keep TB endpoint scores separate. The HF modes pin the public Meter and one provider per setup. Official HF Sandbox scheduling, provider pools and result audits may differ. No scores are submitted.

## Interpreting failures

Each task runs in two successive offline containers with 2 CPUs and 8 GiB of memory. The job reclaims unused SDK space on the hosted VM and checks for 20 GiB free after pulling the task image. Insufficient space, setup errors and missing grades leave the run incomplete. Use a runner with more disk for tasks that cannot fit. The job limit is 315 minutes, including up to 180 minutes of agent time and 30 minutes of verification.

The original task instructions require a Git commit. The workflow sets an identity inside the disposable repository and executes the pinned collect command. It never commits the agent's changes for it. Inspect the patch byte count if a graded task fails. A completed verifier reward of zero is a valid failure. Only filtered JSON is uploaded for each trial. Public artifacts contain the mode, task, commit, stage, status, timing, exit code and patch size where available. The raw trajectory, patch, model replies and verifier output stay on the ephemeral VM.

Run local checks with `python3 -B -m unittest discover -s eval`, `go test ./eval/tbproxy` and `actionlint .github/workflows/deepswe.yml`.
