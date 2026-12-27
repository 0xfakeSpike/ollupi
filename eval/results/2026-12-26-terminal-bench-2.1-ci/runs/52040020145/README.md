# Terminal-Bench 2.1 · P0 重测

[本次运行](https://github.com/0xfakeSpike/ollupi/actions/runs/52040020145)在 `2980e89` 上重测[上一轮](https://github.com/0xfakeSpike/ollupi/actions/runs/51976013823)的 6 道非零退出题和 3 道超时题。使用 `qwen4-35b-a3b`，上下文 1,000,000，常规单次输出上限 32,768。原题时限、题库版本和沙箱版本保持一致。[本轮数据](results.json)按题汇总，表中用例数链接到相应原始轨迹。

**2 题通过，7 题未通过，全部获得判分。** 同一组 9 题的通过用例数从 4/29 增至 13/29。`path-tracing` 在超时前已交付通过全部检查的结果，`mcmc-sampling-stan` 从超时变为正常完成。两题均按验证器 reward 计分。[78 题合并成绩](../../../2026-12-26-terminal-bench-2.1-merged/README.md)从 58/76 升至 60/76，另有 2 题未判分。

## 每道题的变化

| 题目 | 上次用例 | 本次用例 | 本次判分 | 上次终止 | 本次终止 | 请求数 | 截断次数 | 恢复请求数 |
|---|---:|---:|---|---|---|---:|---:|---:|
| `write-compressor` | [0/3](../51976013823/trials/write-compressor.json) | [1/3](../../trials/write-compressor.json) | 未通过 | 非零退出 | 超时 | 23 | 1 | 1 |
| `regex-chess` | [0/4](../51976013823/trials/regex-chess.json) | [0/4](../../trials/regex-chess.json) | 未通过 | 非零退出 | 非零退出 | 5 | 3 | 2 |
| `gpt2-codegolf` | [0/1](../51976013823/trials/gpt2-codegolf.json) | [0/1](../../trials/gpt2-codegolf.json) | 未通过 | 非零退出 | 无异常 | 51 | 0 | 0 |
| `make-mips-interpreter` | [0/3](../51976013823/trials/make-mips-interpreter.json) | [0/3](../../trials/make-mips-interpreter.json) | 未通过 | 非零退出 | 超时 | 66 | 0 | 0 |
| `path-tracing` | [0/5](../51976013823/trials/path-tracing.json) | [5/5](../../trials/path-tracing.json) | 通过 | 非零退出 | 超时 | 24 | 1 | 1 |
| `extract-moves-from-video` | [0/2](../51976013823/trials/extract-moves-from-video.json) | [0/2](../../trials/extract-moves-from-video.json) | 未通过 | 非零退出 | 超时 | 64 | 0 | 0 |
| `make-doom-for-mips` | [0/3](../51976013823/trials/make-doom-for-mips.json) | [0/3](../../trials/make-doom-for-mips.json) | 未通过 | 超时 | 超时 | 42 | 0 | 0 |
| `mcmc-sampling-stan` | [4/6](../51976013823/trials/mcmc-sampling-stan.json) | [6/6](../../trials/mcmc-sampling-stan.json) | 通过 | 超时 | 无异常 | 31 | 0 | 0 |
| `train-fasttext` | [0/2](../51976013823/trials/train-fasttext.json) | [1/2](../../trials/train-fasttext.json) | 未通过 | 超时 | 超时 | 40 | 0 | 0 |

## 请求诊断发现

- 346 次模型请求均记录到 HTTP 200，未记录 HTTP 重试、欠费、限流或空闲超时。4 次在整题到时后被取消。HTTP 200 只说明请求获得响应，仍可出现生成截断或取消。上一轮没有这类指标，无法反推当时是否欠费。
- 5 次截断全部为 `cut_reasoning`。其中 `path-tracing` 和 `write-compressor` 各在一次截断后恢复了工具调用，前者 5/5，后者 1/3。这说明恢复后可以继续执行，不能据此保证通过。
- `regex-chess` 的第 3 至 5 次请求分别耗时 371、350、51 秒，连续用完 32,768、32,768 和 4,096 个输出 token，合计 69,632 个均被计作推理 tokens，未产生工具调用。最后一次短恢复也被截断，程序按恢复上限退出。该题最大实测输入只有 8,589 tokens。
- `make-doom-for-mips`、`make-mips-interpreter` 和 `path-tracing` 的单次输入峰值超过原来的 131,072。更长上下文确实被用到。由于上下文、输出上限和恢复逻辑同时变化，且每题仅重测一次，无法把新增通过数归因于某一项改动。

## 时间花在哪里

按进程内的请求或命令时间区间分别合并重叠部分。命令只计 run_command，未结束的按作答结束时间截断估算。两列可相互重叠，也未覆盖所有工具，不能直接相加。单位为秒。

| 题目 | 作答 / 时限 | 请求占用 | 命令占用 | 峰值输入 tokens | 未通过的检查 |
|---|---:|---:|---:|---:|---|
| `write-compressor` | 900.3 / 900 | 897.8 | 0.8 | 62,737 | `test_decompression_produces_original`、`test_compression_size` |
| `regex-chess` | 774.0 / 3600 | 773.4 | 0.0 | 8,589 | `test_immortal_game`、`test_game_of_century`、`test_naroditsky_ivanchuk`、`test_not_long` |
| `gpt2-codegolf` | 674.2 / 900 | 489.5 | 180.5 | 88,432 | `test_gpt2_implementation` |
| `make-mips-interpreter` | 1800.3 / 1800 | 1758.7 | 10.9 | 261,234 | `test_vm_execution`、`test_frame_bmp_exists`、`test_frame_bmp_similar_to_reference` |
| `path-tracing` | 1800.3 / 1800 | 1785.2 | 12.5 | 208,008 | — |
| `extract-moves-from-video` | 1800.4 / 1800 | 424.1 | 774.8 | 55,391 | `test_solution_file_exists`、`test_solution_content_similarity` |
| `make-doom-for-mips` | 900.3 / 900 | 877.9 | 15.5 | 141,150 | `test_vm_execution`、`test_frame_bmp_exists`、`test_frame_bmp_similar_to_reference` |
| `mcmc-sampling-stan` | 1302.0 / 1800 | 165.8 | 1133.7 | 29,680 | — |
| `train-fasttext` | 3600.3 / 3600 | 205.6 | 3392.9 | 28,787 | `test_accuracy` |

## 下一步建议

1. **优先做剩余时间管理。** 6 次超时中 5 道未通过。两道 MIPS 题和 `write-compressor` 的模型请求占作答时间超过 97%。建议把剩余时间纳入生成预算，预留一次实际运行和最终文件检查的时间。
2. **长命令要保留中间结果。** `train-fasttext` 命令占用约 3,393 秒，未通过精度检查。`extract-moves-from-video` 到时仍在执行命令，文件存在性和内容检查均未通过。优先尽早交付可验证的版本，给长命令设置与剩余时限匹配的停止条件。
3. **单独验证连续截断策略。** `regex-chess` 连续三次截断后仍有约 47 分钟剩余。可对照测试首次截断后要求先执行一个小步骤，若服务支持，再单独测试更低的思考预算。不要把输出上限当作思考预算。
4. **补最终交付校验。** `gpt2-codegolf` 无异常结束，仍有约 226 秒剩余，唯一的实现检查失败。检查名没有包含断言详情，具体错误仍待确认。
