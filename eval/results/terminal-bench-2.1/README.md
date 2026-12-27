# Terminal-Bench 2.1 合并结果（78 / 78 题）

[全部评测](../README.md) · [逐题记录与轨迹](attempts.md) · [本地队列](local/README.md) · [CI 复测分析](ci/README.md)

本地和 CI 共 142 次作答，覆盖 78 题。**43 题只跑一次，35 题合计重跑 64 次**。每题首次记录中，43 题通过、32 题未通过、3 题未判分。重跑后，16 道未通过题和 1 道未判分题转为通过。

## 最新结果

本次选取完整题库 89 题中的 78 题。**60 题通过，16 题未通过，2 题未判分**。已判分通过率为 **78.95%（60/76）**，按全部覆盖题数计算为 **76.92%（60/78）**。

[第四次 CI 重测](https://github.com/0xfakeSpike/ollupi/actions/runs/52040020145)新增通过 `path-tracing` 和 `mcmc-sampling-stan`，已判分通过率从 76.32% 升至 78.95%。详见 [9 题 P0 对照与诊断](ci/runs/52040020145/README.md)。

[第三次 CI 重测](https://github.com/0xfakeSpike/ollupi/actions/runs/51976013823)后，通过数从 54 增至 58，已判分通过率从 71.05% 升至 76.32%。新增通过的题目为 `adaptive-rejection-sampler`、`llm-inference-batching-scheduler`、`query-optimize`、`torch-tensor-parallelism`。`qemu-alpine-ssh` 和 `qemu-startup` 仍未判分。

## 合并方式

按[任务清单](../../tb21-tasks.txt)中的题名去重，优先采用最新 CI 记录，没有 CI 结果时保留本地记录。不同批次的模型、架构和引擎版本有差异，重测又专门选取未通过和未判分的题目。此处的累计通过率仅反映当前进度，不能直接与官方单次评测比较。

| 来源 | 作答次数 | 最新记录数 | 通过 | 未通过 | 未判分 |
|---|---:|---:|---:|---:|---:|
| [本地队列](local/results.json) | 40 | 16 | 16 | 0 | 0 |
| [51888533279](https://github.com/0xfakeSpike/ollupi/actions/runs/51888533279) | 19 | 12 | 12 | 0 | 0 |
| [51910409866](https://github.com/0xfakeSpike/ollupi/actions/runs/51910409866) | 50 | 26 | 26 | 0 | 0 |
| [51976013823](https://github.com/0xfakeSpike/ollupi/actions/runs/51976013823) | 24 | 15 | 4 | 9 | 2 |
| [52040020145](https://github.com/0xfakeSpike/ollupi/actions/runs/52040020145) | 9 | 9 | 2 | 7 | 0 |
| **合计** | 142 | 78 | 60 | 16 | 2 |

表中判分仅统计计入合并的记录。[CI 报告](ci/README.md) 包含各轮记录、24 题及 9 题重测对比。另见[当前合并数据](merged.json)、[第四次运行前快照](history/51976013823.json)、[第三次运行前快照](history/51910409866.json)和[首批 58 题快照](history/51888533279.json)。

## 逐题合并结果

| # | 题目 | 判分 | 来源（本地队列或 CI 运行 ID） | 模型 | 架构 | 引擎 |
|---:|---|---|---|---|---|---|
| 1 | `adaptive-rejection-sampler` | 通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 2 | `bn-fit-modify` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 3 | `build-cython-ext` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 4 | `build-pmars` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 5 | `build-pov-ray` | 未通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 6 | `caffe-cifar-10` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 7 | `cancel-async-tasks` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 8 | `chess-best-move` | 未通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 9 | `circuit-fibsqrt` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 10 | `cobol-modernization` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 11 | `code-from-image` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 12 | `compile-compcert` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 13 | `configure-git-webserver` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 14 | `constraints-scheduling` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 15 | `count-dataset-tokens` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 16 | `custom-memory-heap-crash` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 17 | `distribution-search` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 18 | `extract-elf` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 19 | `extract-moves-from-video` | 未通过 | `52040020145` | `qwen4-35b-a3b` | `amd64` | `2980e89` |
| 20 | `filter-js-from-html` | 未通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 21 | `financial-document-processor` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 22 | `fix-git` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 23 | `fix-ocaml-gc` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 24 | `gcode-to-text` | 未通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 25 | `git-leak-recovery` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 26 | `git-multibranch` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 27 | `gpt2-codegolf` | 未通过 | `52040020145` | `qwen4-35b-a3b` | `amd64` | `2980e89` |
| 28 | `headless-terminal` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 29 | `hf-model-inference` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 30 | `install-windows-3.11` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 31 | `kv-store-grpc` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 32 | `large-scale-text-editing` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 33 | `largest-eigenval` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 34 | `llm-inference-batching-scheduler` | 通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 35 | `log-summary-date-ranges` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 36 | `mailman` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 37 | `make-doom-for-mips` | 未通过 | `52040020145` | `qwen4-35b-a3b` | `amd64` | `2980e89` |
| 38 | `make-mips-interpreter` | 未通过 | `52040020145` | `qwen4-35b-a3b` | `amd64` | `2980e89` |
| 39 | `mcmc-sampling-stan` | 通过 | `52040020145` | `qwen4-35b-a3b` | `amd64` | `2980e89` |
| 40 | `merge-diff-arc-agi-task` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 41 | `model-extraction-relu-logits` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 42 | `modernize-scientific-stack` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 43 | `mteb-leaderboard` | 未通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 44 | `mteb-retrieve` | 未通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 45 | `multi-source-data-merger` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 46 | `nginx-request-logging` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 47 | `openssl-selfsigned-cert` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 48 | `overfull-hbox` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 49 | `path-tracing` | 通过 | `52040020145` | `qwen4-35b-a3b` | `amd64` | `2980e89` |
| 50 | `path-tracing-reverse` | 未通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 51 | `polyglot-c-py` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 52 | `polyglot-rust-c` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 53 | `portfolio-optimization` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 54 | `prove-plus-comm` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 55 | `pypi-server` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 56 | `pytorch-model-cli` | 通过 | `local-tb21-20261224` | `local/qwen4` | `arm64` | `9d6e482` |
| 57 | `pytorch-model-recovery` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 58 | `qemu-alpine-ssh` | 未判分 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 59 | `qemu-startup` | 未判分 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 60 | `query-optimize` | 通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 61 | `raman-fitting` | 未通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 62 | `regex-chess` | 未通过 | `52040020145` | `qwen4-35b-a3b` | `amd64` | `2980e89` |
| 63 | `regex-log` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 64 | `reshard-c4-data` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 65 | `rstan-to-pystan` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 66 | `sam-cell-seg` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 67 | `sanitize-git-repo` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 68 | `schemelike-metacircular-eval` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 69 | `sparql-university` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 70 | `sqlite-db-truncate` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 71 | `sqlite-with-gcov` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 72 | `torch-pipeline-parallelism` | 未通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 73 | `torch-tensor-parallelism` | 通过 | `51976013823` | `qwen4-35b-a3b` | `amd64` | `de33975` |
| 74 | `train-fasttext` | 未通过 | `52040020145` | `qwen4-35b-a3b` | `amd64` | `2980e89` |
| 75 | `tune-mjcf` | 通过 | `51888533279` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 76 | `video-processing` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 77 | `winning-avg-corewars` | 通过 | `51910409866` | `qwen4-35b-a3b` | `amd64` | `a4618f2` |
| 78 | `write-compressor` | 未通过 | `52040020145` | `qwen4-35b-a3b` | `amd64` | `2980e89` |
