# Ollupi 在 Terminal-Bench 2.1 上的 GitHub Actions 评测结果

[返回 78 题汇总](../README.md) · [查看每题历次作答](../attempts.md)

四次运行共 102 次作答，按题名取最新记录，覆盖 62 题。**44 题通过，16 题未通过，2 题未判分**。已判分通过率为 **73.33%（44/60）**，按全部覆盖题数计算为 **70.97%（44/62）**。

| GitHub Actions | 题数 | 通过 | 未通过 | 未判分 | 已判分通过率 | 通过用例 | 数据 |
|---|---:|---:|---:|---:|---:|---:|---|
| [51888533279](https://github.com/0xfakeSpike/ollupi/actions/runs/51888533279) | 19 | 12 | 7 | 0 | 63.16% | 44/65 | [本次结果](runs/51888533279/results.json) |
| [51910409866](https://github.com/0xfakeSpike/ollupi/actions/runs/51910409866) | 50 | 26 | 22 | 2 | 54.17% | 147/188 | [本次结果](runs/51910409866/results.json) |
| [51976013823](https://github.com/0xfakeSpike/ollupi/actions/runs/51976013823) | 24 | 4 | 18 | 2 | 18.18% | 36/74 | [本次结果](runs/51976013823/results.json) |
| [52040020145](https://github.com/0xfakeSpike/ollupi/actions/runs/52040020145) | 9 | 2 | 7 | 0 | 22.22% | 13/29 | [本次结果](runs/52040020145/results.json) |
| **去重后** | 62 | 44 | 16 | 2 | 73.33% | 195/224 | [汇总](results.json) |

## 第四次运行 · P0 重测 9 题

新增通过 `path-tracing` 和 `mcmc-sampling-stan`。上次 6 道非零退出、3 道超时，本次 1 道非零退出、6 道超时、2 道无异常。超时的 `path-tracing` 已通过全部用例。346 次模型请求均记录到 HTTP 200，出现了 5 次纯推理截断。详见[逐题对照、请求诊断和时间分析](runs/52040020145/README.md)。

## 第三次运行 · 24 题重测

[18 道未通过题的逐题复盘与优化建议](failure-analysis.md) 也单独分析了两道未判分的 QEMU 题。

第三次运行只重测上次未通过的 22 题和未判分的 2 题。新增通过的 4 题为 `adaptive-rejection-sampler`、`llm-inference-batching-scheduler`、`query-optimize`、`torch-tensor-parallelism`。两道 QEMU 题仍没有测试用例结果，导致工作流汇总失败。

在这 24 题中，`NonZeroAgentExitCodeError` 从 11 次降至 6 次，`AgentTimeoutError` 从 4 次降至 3 次。4 道新增通过题中，上次有 1 道异常退出、1 道超时、2 道没有记录异常。产物不含上游 API 响应，无法将变化归因于余额。

下表的用例数链接到各次轨迹。[首轮轨迹](runs/51888533279/trials)保留全部 19 题，其中 7 题在第二轮重跑。

| 题目 | 上次用例 | 重测用例 | 重测判分 | 上次异常 | 重测异常 |
|---|---:|---:|---|---|---|
| `adaptive-rejection-sampler` | [8/9](runs/51910409866/trials/adaptive-rejection-sampler.json) | [9/9](runs/51976013823/trials/adaptive-rejection-sampler.json) | 通过 | `AgentTimeoutError` | — |
| `build-pov-ray` | [0/3](runs/51910409866/trials/build-pov-ray.json) | [2/3](runs/51976013823/trials/build-pov-ray.json) | 未通过 | `NonZeroAgentExitCodeError` | — |
| `chess-best-move` | [0/1](runs/51910409866/trials/chess-best-move.json) | [0/1](runs/51976013823/trials/chess-best-move.json) | 未通过 | — | — |
| `extract-moves-from-video` | [0/2](runs/51910409866/trials/extract-moves-from-video.json) | [0/2](runs/51976013823/trials/extract-moves-from-video.json) | 未通过 | `NonZeroAgentExitCodeError` | `NonZeroAgentExitCodeError` |
| `filter-js-from-html` | [0/2](runs/51910409866/trials/filter-js-from-html.json) | [0/2](runs/51976013823/trials/filter-js-from-html.json) | 未通过 | `NonZeroAgentExitCodeError` | — |
| `gcode-to-text` | [0/2](runs/51910409866/trials/gcode-to-text.json) | [1/2](runs/51976013823/trials/gcode-to-text.json) | 未通过 | `AgentTimeoutError` | — |
| `gpt2-codegolf` | [0/1](runs/51910409866/trials/gpt2-codegolf.json) | [0/1](runs/51976013823/trials/gpt2-codegolf.json) | 未通过 | `AgentTimeoutError` | `NonZeroAgentExitCodeError` |
| `llm-inference-batching-scheduler` | [5/6](runs/51910409866/trials/llm-inference-batching-scheduler.json) | [6/6](runs/51976013823/trials/llm-inference-batching-scheduler.json) | 通过 | `NonZeroAgentExitCodeError` | — |
| `make-doom-for-mips` | [0/3](runs/51910409866/trials/make-doom-for-mips.json) | [0/3](runs/51976013823/trials/make-doom-for-mips.json) | 未通过 | `AgentTimeoutError` | `AgentTimeoutError` |
| `make-mips-interpreter` | [0/3](runs/51910409866/trials/make-mips-interpreter.json) | [0/3](runs/51976013823/trials/make-mips-interpreter.json) | 未通过 | `NonZeroAgentExitCodeError` | `NonZeroAgentExitCodeError` |
| `mcmc-sampling-stan` | [4/6](runs/51910409866/trials/mcmc-sampling-stan.json) | [4/6](runs/51976013823/trials/mcmc-sampling-stan.json) | 未通过 | — | `AgentTimeoutError` |
| `mteb-leaderboard` | [1/2](runs/51910409866/trials/mteb-leaderboard.json) | [1/2](runs/51976013823/trials/mteb-leaderboard.json) | 未通过 | — | — |
| `mteb-retrieve` | [1/2](runs/51910409866/trials/mteb-retrieve.json) | [1/2](runs/51976013823/trials/mteb-retrieve.json) | 未通过 | — | — |
| `path-tracing` | [4/5](runs/51910409866/trials/path-tracing.json) | [0/5](runs/51976013823/trials/path-tracing.json) | 未通过 | `NonZeroAgentExitCodeError` | `NonZeroAgentExitCodeError` |
| `path-tracing-reverse` | [2/3](runs/51910409866/trials/path-tracing-reverse.json) | [0/3](runs/51976013823/trials/path-tracing-reverse.json) | 未通过 | — | — |
| `qemu-alpine-ssh` | [0/0](runs/51910409866/trials/qemu-alpine-ssh.json) | [0/0](runs/51976013823/trials/qemu-alpine-ssh.json) | 未判分 | `NonZeroAgentExitCodeError` | — |
| `qemu-startup` | [0/0](runs/51910409866/trials/qemu-startup.json) | [0/0](runs/51976013823/trials/qemu-startup.json) | 未判分 | `NonZeroAgentExitCodeError` | — |
| `query-optimize` | [5/6](runs/51910409866/trials/query-optimize.json) | [6/6](runs/51976013823/trials/query-optimize.json) | 通过 | — | — |
| `raman-fitting` | [1/3](runs/51910409866/trials/raman-fitting.json) | [1/3](runs/51976013823/trials/raman-fitting.json) | 未通过 | — | — |
| `regex-chess` | [0/4](runs/51910409866/trials/regex-chess.json) | [0/4](runs/51976013823/trials/regex-chess.json) | 未通过 | `NonZeroAgentExitCodeError` | `NonZeroAgentExitCodeError` |
| `torch-pipeline-parallelism` | [0/3](runs/51910409866/trials/torch-pipeline-parallelism.json) | [2/3](runs/51976013823/trials/torch-pipeline-parallelism.json) | 未通过 | `NonZeroAgentExitCodeError` | — |
| `torch-tensor-parallelism` | [1/3](runs/51910409866/trials/torch-tensor-parallelism.json) | [3/3](runs/51976013823/trials/torch-tensor-parallelism.json) | 通过 | — | — |
| `train-fasttext` | [1/2](runs/51910409866/trials/train-fasttext.json) | [0/2](runs/51976013823/trials/train-fasttext.json) | 未通过 | — | `AgentTimeoutError` |
| `write-compressor` | [0/3](runs/51910409866/trials/write-compressor.json) | [0/3](runs/51976013823/trials/write-compressor.json) | 未通过 | `NonZeroAgentExitCodeError` | `NonZeroAgentExitCodeError` |

## 逐题结果

序号沿用 [78 题清单](../../../tb21-tasks.txt)。[合并报告](../README.md) 还包含 16 道仅在本地运行的题目。

| 序号 | 题目 | 运行 ID | 判分 | 通过用例 | 作答秒数 | 时限秒数 | 异常 |
|---:|---|---|---|---:|---:|---:|---|
| 1 | [`adaptive-rejection-sampler`](runs/51976013823/trials/adaptive-rejection-sampler.json) | 51976013823 | 通过 | 9/9 | 781.2 | 900 | — |
| 2 | [`bn-fit-modify`](runs/51910409866/trials/bn-fit-modify.json) | 51910409866 | 通过 | 9/9 | 204.04 | 3600 | — |
| 3 | [`build-cython-ext`](runs/51910409866/trials/build-cython-ext.json) | 51910409866 | 通过 | 11/11 | 332.91 | 900 | — |
| 4 | [`build-pmars`](runs/51910409866/trials/build-pmars.json) | 51910409866 | 通过 | 4/4 | 85.76 | 900 | — |
| 5 | [`build-pov-ray`](runs/51976013823/trials/build-pov-ray.json) | 51976013823 | 未通过 | 2/3 | 622.75 | 12000 | — |
| 6 | [`caffe-cifar-10`](runs/51910409866/trials/caffe-cifar-10.json) | 51910409866 | 通过 | 6/6 | 722.93 | 3600 | — |
| 8 | [`chess-best-move`](runs/51976013823/trials/chess-best-move.json) | 51976013823 | 未通过 | 0/1 | 500.9 | 900 | — |
| 12 | [`compile-compcert`](runs/51910409866/trials/compile-compcert.json) | 51910409866 | 通过 | 3/3 | 1964.25 | 2400 | — |
| 17 | [`distribution-search`](runs/51910409866/trials/distribution-search.json) | 51910409866 | 通过 | 4/4 | 148.85 | 3600 | — |
| 18 | [`extract-elf`](runs/51910409866/trials/extract-elf.json) | 51910409866 | 通过 | 2/2 | 142.95 | 900 | — |
| 19 | [`extract-moves-from-video`](runs/52040020145/trials/extract-moves-from-video.json) | 52040020145 | 未通过 | 0/2 | 1800.41 | 1800 | `AgentTimeoutError` |
| 20 | [`filter-js-from-html`](runs/51976013823/trials/filter-js-from-html.json) | 51976013823 | 未通过 | 0/2 | 378.45 | 1800 | — |
| 21 | [`financial-document-processor`](runs/51910409866/trials/financial-document-processor.json) | 51910409866 | 通过 | 7/7 | 198.1 | 1200 | — |
| 22 | [`fix-git`](runs/51910409866/trials/fix-git.json) | 51910409866 | 通过 | 2/2 | 36.52 | 900 | — |
| 23 | [`fix-ocaml-gc`](runs/51910409866/trials/fix-ocaml-gc.json) | 51910409866 | 通过 | 1/1 | 528.87 | 3600 | — |
| 24 | [`gcode-to-text`](runs/51976013823/trials/gcode-to-text.json) | 51976013823 | 未通过 | 1/2 | 376.77 | 900 | — |
| 25 | [`git-leak-recovery`](runs/51910409866/trials/git-leak-recovery.json) | 51910409866 | 通过 | 5/5 | 34.18 | 900 | — |
| 26 | [`git-multibranch`](runs/51910409866/trials/git-multibranch.json) | 51910409866 | 通过 | 1/1 | 129.73 | 900 | — |
| 27 | [`gpt2-codegolf`](runs/52040020145/trials/gpt2-codegolf.json) | 52040020145 | 未通过 | 0/1 | 674.16 | 900 | — |
| 28 | [`headless-terminal`](runs/51910409866/trials/headless-terminal.json) | 51910409866 | 通过 | 7/7 | 184.14 | 900 | — |
| 29 | [`hf-model-inference`](runs/51910409866/trials/hf-model-inference.json) | 51910409866 | 通过 | 4/4 | 103.73 | 900 | — |
| 30 | [`install-windows-3.11`](runs/51910409866/trials/install-windows-3.11.json) | 51910409866 | 通过 | 4/4 | 3190.52 | 3600 | — |
| 33 | [`largest-eigenval`](runs/51910409866/trials/largest-eigenval.json) | 51910409866 | 通过 | 3/3 | 321.34 | 900 | — |
| 34 | [`llm-inference-batching-scheduler`](runs/51976013823/trials/llm-inference-batching-scheduler.json) | 51976013823 | 通过 | 6/6 | 738.41 | 1800 | — |
| 36 | [`mailman`](runs/51910409866/trials/mailman.json) | 51910409866 | 通过 | 3/3 | 1536.56 | 1800 | — |
| 37 | [`make-doom-for-mips`](runs/52040020145/trials/make-doom-for-mips.json) | 52040020145 | 未通过 | 0/3 | 900.3 | 900 | `AgentTimeoutError` |
| 38 | [`make-mips-interpreter`](runs/52040020145/trials/make-mips-interpreter.json) | 52040020145 | 未通过 | 0/3 | 1800.31 | 1800 | `AgentTimeoutError` |
| 39 | [`mcmc-sampling-stan`](runs/52040020145/trials/mcmc-sampling-stan.json) | 52040020145 | 通过 | 6/6 | 1302.01 | 1800 | — |
| 40 | [`merge-diff-arc-agi-task`](runs/51910409866/trials/merge-diff-arc-agi-task.json) | 51910409866 | 通过 | 5/5 | 144.41 | 900 | — |
| 41 | [`model-extraction-relu-logits`](runs/51910409866/trials/model-extraction-relu-logits.json) | 51910409866 | 通过 | 1/1 | 171.56 | 900 | — |
| 42 | [`modernize-scientific-stack`](runs/51910409866/trials/modernize-scientific-stack.json) | 51910409866 | 通过 | 2/2 | 28.3 | 600 | — |
| 43 | [`mteb-leaderboard`](runs/51976013823/trials/mteb-leaderboard.json) | 51976013823 | 未通过 | 1/2 | 190.13 | 3600 | — |
| 44 | [`mteb-retrieve`](runs/51976013823/trials/mteb-retrieve.json) | 51976013823 | 未通过 | 1/2 | 56.72 | 1800 | — |
| 46 | [`nginx-request-logging`](runs/51910409866/trials/nginx-request-logging.json) | 51910409866 | 通过 | 8/8 | 84.68 | 900 | — |
| 48 | [`overfull-hbox`](runs/51910409866/trials/overfull-hbox.json) | 51910409866 | 通过 | 4/4 | 121.08 | 750 | — |
| 49 | [`path-tracing`](runs/52040020145/trials/path-tracing.json) | 52040020145 | 通过 | 5/5 | 1800.31 | 1800 | `AgentTimeoutError` |
| 50 | [`path-tracing-reverse`](runs/51976013823/trials/path-tracing-reverse.json) | 51976013823 | 未通过 | 0/3 | 163.64 | 1800 | — |
| 53 | [`portfolio-optimization`](runs/51888533279/trials/portfolio-optimization.json) | 51888533279 | 通过 | 4/4 | 103.11 | 3600 | — |
| 54 | [`prove-plus-comm`](runs/51888533279/trials/prove-plus-comm.json) | 51888533279 | 通过 | 4/4 | 29.42 | 900 | — |
| 55 | [`pypi-server`](runs/51888533279/trials/pypi-server.json) | 51888533279 | 通过 | 1/1 | 749.41 | 900 | — |
| 57 | [`pytorch-model-recovery`](runs/51888533279/trials/pytorch-model-recovery.json) | 51888533279 | 通过 | 5/5 | 64.44 | 900 | — |
| 58 | [`qemu-alpine-ssh`](runs/51976013823/trials/qemu-alpine-ssh.json) | 51976013823 | 未判分 | 0/0 | 172.48 | 900 | — |
| 59 | [`qemu-startup`](runs/51976013823/trials/qemu-startup.json) | 51976013823 | 未判分 | 0/0 | 85.93 | 900 | — |
| 60 | [`query-optimize`](runs/51976013823/trials/query-optimize.json) | 51976013823 | 通过 | 6/6 | 337.06 | 900 | — |
| 61 | [`raman-fitting`](runs/51976013823/trials/raman-fitting.json) | 51976013823 | 未通过 | 1/3 | 323.24 | 900 | — |
| 62 | [`regex-chess`](runs/52040020145/trials/regex-chess.json) | 52040020145 | 未通过 | 0/4 | 774.03 | 3600 | `NonZeroAgentExitCodeError` |
| 63 | [`regex-log`](runs/51888533279/trials/regex-log.json) | 51888533279 | 通过 | 1/1 | 464.18 | 900 | — |
| 64 | [`reshard-c4-data`](runs/51888533279/trials/reshard-c4-data.json) | 51888533279 | 通过 | 1/1 | 965.29 | 3600 | — |
| 65 | [`rstan-to-pystan`](runs/51888533279/trials/rstan-to-pystan.json) | 51888533279 | 通过 | 6/6 | 925.72 | 1800 | — |
| 66 | [`sam-cell-seg`](runs/51910409866/trials/sam-cell-seg.json) | 51910409866 | 通过 | 9/9 | 904.76 | 7200 | — |
| 67 | [`sanitize-git-repo`](runs/51888533279/trials/sanitize-git-repo.json) | 51888533279 | 通过 | 3/3 | 103.4 | 900 | — |
| 68 | [`schemelike-metacircular-eval`](runs/51888533279/trials/schemelike-metacircular-eval.json) | 51888533279 | 通过 | 1/1 | 454.7 | 2400 | — |
| 69 | [`sparql-university`](runs/51888533279/trials/sparql-university.json) | 51888533279 | 通过 | 3/3 | 94.83 | 900 | — |
| 70 | [`sqlite-db-truncate`](runs/51910409866/trials/sqlite-db-truncate.json) | 51910409866 | 通过 | 1/1 | 123.36 | 900 | — |
| 71 | [`sqlite-with-gcov`](runs/51888533279/trials/sqlite-with-gcov.json) | 51888533279 | 通过 | 3/3 | 160.26 | 900 | — |
| 72 | [`torch-pipeline-parallelism`](runs/51976013823/trials/torch-pipeline-parallelism.json) | 51976013823 | 未通过 | 2/3 | 130.95 | 900 | — |
| 73 | [`torch-tensor-parallelism`](runs/51976013823/trials/torch-tensor-parallelism.json) | 51976013823 | 通过 | 3/3 | 163.98 | 900 | — |
| 74 | [`train-fasttext`](runs/52040020145/trials/train-fasttext.json) | 52040020145 | 未通过 | 1/2 | 3600.27 | 3600 | `AgentTimeoutError` |
| 75 | [`tune-mjcf`](runs/51888533279/trials/tune-mjcf.json) | 51888533279 | 通过 | 4/4 | 471.19 | 900 | — |
| 76 | [`video-processing`](runs/51910409866/trials/video-processing.json) | 51910409866 | 通过 | 5/5 | 586.84 | 3600 | — |
| 77 | [`winning-avg-corewars`](runs/51910409866/trials/winning-avg-corewars.json) | 51910409866 | 通过 | 3/3 | 768.3 | 3600 | — |
| 78 | [`write-compressor`](runs/52040020145/trials/write-compressor.json) | 52040020145 | 未通过 | 1/3 | 900.28 | 900 | `AgentTimeoutError` |

## 运行条件

四次均使用 `terminal-bench@2.1`（`12b7565`）、Harbor `0.25.0`、`qwen4-35b-a3b` 和 `ollupi-sandbox-linux`（`a0caabd`），在 GitHub Actions `ubuntu-24.04`（`amd64` / `container`）按原题时限运行，每批每题一次。前两次 Ollupi 版本为 `a4618f2`，第三次为 `de33975`，前三次上下文均为 131,072 tokens。第四次为 `2980e89`，上下文 1,000,000，常规单次输出上限 32,768。汇总数据的顶层 context 为 null，具体配置见各批次 runs 记录。
