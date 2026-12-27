# 评测结果

按题库版本查看。每道题只占一行，点「逐题记录」可以对照首次作答和历次重跑。表中分母为已判分题数，未判分单列。

| 评测 | 覆盖题数 | 重跑次数 | 首次通过 / 已判分 | 最新通过 / 已判分 | 最新未判分 | 明细 |
|---|---:|---:|---:|---:|---:|---|
| [Terminal-Bench 2.1](terminal-bench-2.1/README.md) | 78 | 64 | 43/75 | 60/76 | 2 | [逐题记录](terminal-bench-2.1/attempts.md) |
| [Terminal-Bench 4.1.0](terminal-bench-4.1/README.md) | 49 | 0 | 2/47 | 2/47 | 2 | [失败分析](terminal-bench-4.1/failure-analysis.md) |
| [Terminal-Bench 2.0](terminal-bench-2.0/README.md) | 81 | 14 | 28/70 | 30/77 | 4 | [逐题记录](terminal-bench-2.0/attempts.md) |

**如何读表**　首次取每题最早一条正式记录，最新取最后一条，即使该轮未判分也保留。重跑次数等于正式记录数减去覆盖题数。2.0 和 2.1 都只选取了部分题目，后续有针对性地重跑了失败题，且构建或模型有变化。4.1.0 的作答时限减半。这些结果用于跟踪进度，不能据此比较版本优劣或推算官方榜单成绩。

## 专项验证

- [2.0 smoke 与补丁复测](terminal-bench-2.0/README.md#专项验证) 首轮通过 7/10 题。之后 18 次作答集中在 3 道失败题，保留各构建和时限下的结果。
- [Qwen4 离线探针](offline-qwen4/README.md) 首轮 10/10 题通过，抽取 3 题各重复 3 次，9 次均通过。离线检查与 Terminal-Bench 分开统计。

## 追加记录

同一题库版本、同一评测目标的续跑或重跑放在原目录，保留运行 ID 和构建信息。数据集修订、题单或时限变化时先确认可比性，专项诊断单列。阶段快照、合并报告、只重放判分器的记录都不增加作答次数。

2.1 的每轮 CI 存入 `terminal-bench-2.1/ci/runs/<run_id>/`，其中 `results.json` 是本轮记录，`trials/<task>.json` 是对应轨迹。仓库根目录运行 `python3 eval/result_history.py` 可从 2.0 和 2.1 的原始记录重建两份 `attempts.md`。新增运行后同步更新版本汇总和本页。
