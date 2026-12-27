# Terminal-Bench 2.0

[全部评测](../README.md) · [逐题记录](attempts.md) · [首次判分分析](baseline/analysis-63.md)

本地 Qwen4 队列从 89 题中纳入 81 题。按每题最新记录，**30 题通过、47 题未通过、4 题未判分**。两版引擎合计 95 次正式记录，包含 14 次重跑。

| 阶段 | 新题 | 重跑 | 通过 | 未通过 | 未判分 |
|---|---:|---:|---:|---:|---:|
| 12 月 13 日 [v0.35.41](baseline/README.md) | 79 | 0 | 27 | 41 | 11 |
| 12 月 14 日 [v0.35.47 续跑](recovery/README.md) | 2 | 14 | 3 | 9 | 4 |

[原队列](baseline/status.md)暂停的两题在[续跑](recovery/status.md)中首次留下正式记录，一题通过、一题未通过。按每题首次记录统计，共 28/70 题通过。另有 7 道原先未判分的题在重跑后得到判分，其中 2 题通过，5 题未通过。只重放判分器的 3 次诊断没有覆盖原始结果。

## 专项验证

12 月 21 日的 smoke 只测 10 题。后续补丁验证使用不同构建，最后一组还延长了作答时限。以下结果按尝试次数展示，全部与上面的 81 题分开统计。

| 验证范围 | 通过 / 已判分 | 未判分 | 说明 |
|---|---:|---:|---|
| [smoke](smoke/README.md) | 7/10 | 0 | 每题一次 |
| [独立验证规则](smoke/checks/README.md) | 5/9 | 0 | 三道失败题各跑三次 |
| [验收提醒](smoke/acceptance/acceptance.json) | 0/2 | 1 | 只测 `cancel-async-tasks`，900 秒 |
| [签名检查](smoke/acceptance/caller.json) | 1/3 | 0 | 同题，900 秒 |
| [异常退出提醒](smoke/acceptance/exit.json) | 2/3 | 0 | 同题，1800 秒 |

[逐轮对照](smoke/acceptance/README.md)保留了每次的用例结果、超时和模型服务中断情况。
