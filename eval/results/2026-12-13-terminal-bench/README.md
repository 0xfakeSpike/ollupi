# Terminal-Bench 2.0 with local Qwen4

[Progress and per-task metrics](progress.json) track the 89 entries in Harbor's Terminal-Bench 2.0 manifest, pinned to `69671fbaac6d67a7ef0dfec016cc38a64ef7a77c`. The local queue schedules 81 tasks. Eight tasks are excluded from execution and scoring. This run cannot be compared with the public leaderboard.

- Ollupi v0.35.41 with the local evaluation workspace fix, Harbor 0.25.0, local Qwen4 via the OpenAI-compatible API. One attempt per included task. Task-specific agent and verifier timeouts and resources come from the dataset. Up to two tasks share one local model server.
- Apple M6, Colima, Linux arm64, official amd64 task images. Ollupi runs as a native static arm64 binary inside each task container. SHA-256 `aabe82e734bf99f7a98b8bea692d4015f229c25e6b237ea1c9da11c215608d11`. Official test scripts run inside the task containers. Local caches serve verifier dependencies.
- The first emulated amd64 agent crashed during fix-git and the verifier failed both checks. Its diagnostic job `2026-12-13__17-31-10-tb-fix-git` remains separate. The native agent reran the task in a clean container. Its result is included.
- A job name points to a local directory under `eval/jobs`. Raw prompts, tool arguments and logs remain there. The per-task field `failed` counts unsuccessful tool calls. The field `status` records the task outcome.
- Only tasks with verifier output and reward are marked pass or fail. Unverified runs, unavailable images and exclusions are counted separately. Input tokens include cache hits. Agent time excludes image preparation and scoring.

## Local execution notes

See [the live task table](status.md) for individual results. From the jobs started at 23:05 on December 13 (UTC+8), a separate Colima profile on the external SSD stores Docker layers and build data. The original Docker context remains the user's default. The two profiles use the same Ollupi binary and official task images. Logs and result files remain in the repository's local jobs directory.

- The SSD profile uses a local HTTP cache for public Debian and Ubuntu packages with the Aliyun mirror and original repositories as fallback. APT signature checks remain enabled. The local Python cache checks interpreter downloads against the hashes in the pinned uv binary. The verifier may use a local index of official PyTorch CPU wheels with version and SHA-256 checks when available.
- The interrupted runs of `cobol-modernization` and `multi-source-data-merger` were archived locally. The queue leaves these tasks until after new tasks. Shell startup errors before Harbor created a trial are excluded from the attempt count.
- The `overfull-hbox` verifier timed out. Its separate replay used the saved file changes and original tests in a clean task image. The replay outcome is shown separately in the table. The original record in `progress.json` stays unverified.
- The `adaptive-rejection-sampler` and `build-pmars` agents timed out during dependency installation. An APT lock prevented the verifier from installing its tools. Neither original run yielded a valid score.
- On `tune-mjcf`, MuJoCo aborted during test collection. A clean amd64 task image on the same emulator reproduced the import issue. There is no usable test report for this run.
- On `query-optimize` the agent and verifier both timed out. A separate diagnostic replay uses the exact saved bytes of the single completed write to `/app/sol.sql` in a clean task image, the original test script, one CPU and 2 GiB RAM. The replay allows up to 7200 seconds for the verifier instead of 900. Its results are kept separate from the first attempt.
- On `filter-js-from-html` the verifier timed out. The replay restored the original file write and two recorded edits and reran the same checks in a clean image with the original resource limits and an extended verifier timeout. One of two checks failed. Both this replay and the query replay remain outside the first-attempt results.
- Two QEMU tasks could not install the verifier tools because Bullseye package URLs returned HTTP 404. The missing packages were recovered from Debian's archive, verified against the hashes from the signed APT metadata and tested in clean containers. The old diagnostic queue was replaced before it started by the [v0.35.47 evaluation](../2026-12-14-terminal-bench-recovery/status.md), which includes these tasks and both previously interrupted tasks.

[The 63-result analysis](analysis-63.md) is a fixed intermediate sample. Use the [live task table](status.md) for current progress.
