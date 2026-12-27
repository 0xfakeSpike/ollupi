# Ollupi 和本地 Qwen4 在 Terminal-Bench 2.0 上的首次判分分析

这份快照固定在 2026 年 12 月 14 日 10:55（上海时间）。当时纳入的 81 道题中，63 道有首次判分，10 道没有首次判分，8 道还没结束。另有 8 道题未纳入。原始批次使用 Ollupi `v0.35.41-dirty+af57bca2`，每道题只取一个正式结果。具体环境和先导实验见[测量说明](README.md)。后续结果见[实时进度](status.md)。

**有首次判分的 63 道中，25 道通过，38 道未通过，阶段通过率为 39.7%。** 其中简单题 2/2，中等题 18/39，困难题 5/22。题目按资源和就绪情况进入队列，尚未完成的题目不一定与已完成的题目难度相同。这个比例不能外推到全部题目，也不能直接对标公开榜单。

## 38 道未通过的题是怎样结束的

| 结束方式 | 题数 | 占未通过 | 至少通过一项子检查 |
|---|---:|---:|---:|
| Agent 达到时间上限 | 19 | 50.0% | 7 |
| 单次模型输出达到上限 | 14 | 36.8% | 2 |
| 正常结束，测试未通过 | 4 | 10.5% | 2 |
| 其他模型调用异常 | 1 | 2.6% | 1 |

表中记录的是最后一个可观察到的事件。超时或截断的题能否在增加预算后通过，需要另做对照。另有两道题在 Agent 超时前已写出可用结果，最终仍通过了官方测试。正常结束的 27 道中有 23 道通过，存在容易完成的题更可能正常结束的选择偏差。

## 具体证据和改进顺序

1. **先处理输出截断。** 14 道截断题中，7 道只记录了 0 至 3 次工具调用。评测的[单次输出默认值](../../../main.go)为 8192 token。模型在没有发出工具调用时返回 `finish_reason=length`，[响应检查](../../../../run/model.go)直接报错。建议在剩余时间允许时只补救一次，请模型缩短输出、分步写文件。对比同一任务和同一总时限下首次有效写入、截断次数及最终是否通过。不要直接执行残缺的工具参数。
2. **把执行超时拆开看。** `kv-store-grpc` 在反复尝试安装 gRPC 依赖，判分仍报告缺包。`largest-eigenval` 的 pytest 输出显示 27 项中 23 项通过，4 项速度检查失败。前者需要改善依赖准备，后者需要验证算法性能和模拟环境的影响。应分别记录模型等待、工具运行和环境安装用时，给最后一次验证留出时间。
3. **交卷前核对用户要求。** `polyglot-c-py` 要求单个源文件，额外的编译产物 `cmain` 触发了第一条断言，后续功能无法据此判断。`mteb-leaderboard` 在等待下载时结束，缺少目标文件。`mteb-retrieve` 产出了文件，但内容不符。`video-processing` 通过 3/5 项检查，两个视频的帧定位均有误。文件清单检查只覆盖前两类问题，后两类还要检验输出语义。
4. **用对照实验衡量 Agent 本身。** 选固定的一组题，保留已有通过题作为回归样本。在同一模型、工具权限、镜像、时间限制和并发下比较当前版本和改进版。一次只变一个因素。另做同模型的简单工具循环基线，再用相同 Agent 更换模型。重试成绩单列，并保留失败样本。

## 逐题索引

以下按首次结果分类。子检查是否通过取自 Harbor 的 CTRF 文件，题目通过与否取自 reward。一个 CTRF 用例可能合并多个 pytest 参数实例。工具调用数取自留存的 Agent 日志。未判分和重放结果均不在此表中。

| 题目 | 首次结果 | 结束方式 | 执行秒数 | 工具调用 | CTRF 通过项 |
|---|---|---|---:|---:|---:|
| large-scale-text-editing | 未通过 | 模型调用异常 | 765.1 | 14 | 3/5 |
| mteb-leaderboard | 未通过 | 正常结束 | 3093.2 | 55 | 0/2 |
| mteb-retrieve | 未通过 | 正常结束 | 1075.4 | 12 | 1/2 |
| polyglot-c-py | 未通过 | 正常结束 | 469.4 | 10 | 0/1 |
| video-processing | 未通过 | 正常结束 | 3523.2 | 63 | 3/5 |
| chess-best-move | 未通过 | 输出截断 | 414.4 | 17 | 0/1 |
| circuit-fibsqrt | 未通过 | 输出截断 | 183.9 | 2 | 2/3 |
| feal-differential-cryptanalysis | 未通过 | 输出截断 | 316.8 | 1 | 0/1 |
| feal-linear-cryptanalysis | 未通过 | 输出截断 | 316.0 | 3 | 0/1 |
| fix-ocaml-gc | 未通过 | 输出截断 | 247.6 | 12 | 0/1 |
| path-tracing | 未通过 | 输出截断 | 1728.3 | 30 | 0/5 |
| path-tracing-reverse | 未通过 | 输出截断 | 333.4 | 19 | 0/3 |
| polyglot-rust-c | 未通过 | 输出截断 | 150.7 | 0 | 0/1 |
| regex-chess | 未通过 | 输出截断 | 193.8 | 2 | 0/4 |
| schemelike-metacircular-eval | 未通过 | 输出截断 | 467.8 | 10 | 0/1 |
| sqlite-db-truncate | 未通过 | 输出截断 | 215.5 | 11 | 0/1 |
| torch-pipeline-parallelism | 未通过 | 输出截断 | 146.5 | 3 | 0/3 |
| winning-avg-corewars | 未通过 | 输出截断 | 1858.0 | 41 | 1/3 |
| write-compressor | 未通过 | 输出截断 | 211.2 | 2 | 0/3 |
| build-cython-ext | 未通过 | 执行超时 | 900.0 | 23 | 2/11 |
| caffe-cifar-10 | 未通过 | 执行超时 | 1200.3 | 5 | 0/6 |
| code-from-image | 未通过 | 执行超时 | 1200.4 | 15 | 0/2 |
| compile-compcert | 未通过 | 执行超时 | 2400.2 | 26 | 0/3 |
| configure-git-webserver | 未通过 | 执行超时 | 900.0 | 15 | 0/1 |
| count-dataset-tokens | 未通过 | 执行超时 | 900.1 | 16 | 0/1 |
| custom-memory-heap-crash | 未通过 | 执行超时 | 1800.4 | 18 | 3/6 |
| extract-moves-from-video | 未通过 | 执行超时 | 1800.4 | 16 | 0/2 |
| gcode-to-text | 未通过 | 执行超时 | 900.0 | 26 | 0/2 |
| gpt2-codegolf | 未通过 | 执行超时 | 900.0 | 21 | 0/1 |
| kv-store-grpc | 未通过 | 执行超时 | 900.0 | 6 | 1/7 |
| largest-eigenval | 未通过 | 执行超时 | 900.0 | 13 | 2/3 |
| llm-inference-batching-scheduler | 未通过 | 执行超时 | 1800.0 | 25 | 1/6 |
| mailman | 未通过 | 执行超时 | 1800.3 | 28 | 0/3 |
| make-doom-for-mips | 未通过 | 执行超时 | 900.0 | 25 | 0/3 |
| make-mips-interpreter | 未通过 | 执行超时 | 1800.4 | 20 | 0/3 |
| raman-fitting | 未通过 | 执行超时 | 900.0 | 15 | 0/3 |
| rstan-to-pystan | 未通过 | 执行超时 | 1800.0 | 31 | 1/6 |
| sanitize-git-repo | 未通过 | 执行超时 | 900.0 | 27 | 1/3 |
| bn-fit-modify | 通过 | 正常结束 | 1655.8 | 47 | 9/9 |
| build-pov-ray | 通过 | 正常结束 | 1416.5 | 49 | 3/3 |
| cancel-async-tasks | 通过 | 正常结束 | 168.4 | 10 | 6/6 |
| constraints-scheduling | 通过 | 正常结束 | 123.5 | 15 | 3/3 |
| db-wal-recovery | 通过 | 正常结束 | 251.3 | 9 | 7/7 |
| distribution-search | 通过 | 正常结束 | 138.8 | 6 | 4/4 |
| extract-elf | 通过 | 正常结束 | 422.4 | 14 | 2/2 |
| financial-document-processor | 通过 | 正常结束 | 476.2 | 13 | 7/7 |
| fix-git | 通过 | 正常结束 | 77.6 | 18 | 2/2 |
| git-leak-recovery | 通过 | 正常结束 | 785.2 | 19 | 5/5 |
| git-multibranch | 通过 | 正常结束 | 510.5 | 30 | 1/1 |
| headless-terminal | 通过 | 正常结束 | 617.7 | 11 | 7/7 |
| log-summary-date-ranges | 通过 | 正常结束 | 56.7 | 6 | 2/2 |
| model-extraction-relu-logits | 通过 | 正常结束 | 635.5 | 24 | 1/1 |
| modernize-scientific-stack | 通过 | 正常结束 | 71.8 | 6 | 2/2 |
| nginx-request-logging | 通过 | 正常结束 | 315.6 | 6 | 8/8 |
| openssl-selfsigned-cert | 通过 | 正常结束 | 120.1 | 9 | 6/6 |
| prove-plus-comm | 通过 | 正常结束 | 86.9 | 9 | 4/4 |
| pypi-server | 通过 | 正常结束 | 706.7 | 18 | 1/1 |
| regex-log | 通过 | 正常结束 | 383.6 | 20 | 1/1 |
| reshard-c4-data | 通过 | 正常结束 | 783.9 | 21 | 1/1 |
| sparql-university | 通过 | 正常结束 | 842.8 | 18 | 3/3 |
| sqlite-with-gcov | 通过 | 正常结束 | 633.6 | 15 | 3/3 |
| merge-diff-arc-agi-task | 通过 | 执行超时 | 900.0 | 13 | 5/5 |
| torch-tensor-parallelism | 通过 | 执行超时 | 900.0 | 13 | 3/3 |
