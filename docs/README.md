# Ollupi 开发地图

先读[多用户调度、持久化和分片恢复的设计](https://ollupi.app/zh/intro/why)。[开发手记](https://ollupi.app/zh/journal/)按问题整理提交、测试与原始测量。

排查一条消息时，先拿到会话 ID 和轮次 ID。用同一身份重读会话，把“服务端有记录”和“客户端没收到通知”分开。以下路径从仓库根目录算起。

| 问题 | 先看哪里 | 检查什么 |
|---|---|---|
| 首条消息没发出去或重复出现 | [网关](../gateway/threads.go) → [创建会话](../app/threads.go) → [提交轮次](../app/turns.go) | UUID、请求键和提交事务，详见[生命周期](lifecycle.md) |
| 已写入却没有执行 | [事件流](event-flow.md) → [调度算法](scheduling.md) → [实现](../schedule/) | 当前轮次的等待条件、排队、用户上限和运行槽位 |
| 模型没有看到刚才的内容 | [模型请求](../run/model.go) → [窗口](../prompt/window.go) | 本次选取的记忆、已加载工具、摘要覆盖边界和新附件 |
| 工具卡住或审批意外 | [工具](../run/tools.go) → [策略](../policy/) → [环境](../environment/) | 策略判定、工具开始记录、设备连接与实际沙箱 |
| 重启后状态不符 | [存储架构](architecture.md) → [会话状态](../conversation/) → [SQLite](../store/sqlite/) | 已提交的轮次、条目与模型响应、未完成工具是否有外部副作用 |
| 部署无法启动 | [运行手册](serve.md) → [启动配置](../cmd/ollupi/sandboxes.go) | 服务目录、部署库、默认提供者和密钥来源 |

## 性能评测

[评测方法与复现命令](performance.md)区分两类问题。[bench](../bench/README.md) 测运行时容量和延迟，[eval](../eval/README.md) 测实际任务通过率和每次通过的消耗。

### WebSocket 长连接压测

[单分片阶梯压测](../bench/results/conns-2026-12-18/ladder.md)中，85,000 个空闲连接在 180 秒内零掉线。90,000 档出现 143 次心跳超时关闭。[原始日志](../bench/results/conns-2026-12-18/ladder.log)可核对两端在线数、心跳耗时和关闭原因。

### 异步调度压测

[调度算法与排队诊断](scheduling.md)说明当前版本如何分配会话、模型和工具名额。下图记录历史版本的测量结果。

[2026-12-18 压测报告](../bench/results/stress-2026-12-18/README.md)包含混合负载、突发提交、长工具和持续运行数据。读图时区分整轮耗时和首次模型请求前的等待。下图只看其他 8 名用户的等待和完成轮数，重负载用户单独使用 16 路模型额度。

![默认窗口下，重负载用户从 960 增至 1,152 个会话，其他用户首次请求等待中位数从 7 增至 1,325 毫秒](images/bench-stress-users-zh.svg)

在仓库根目录运行 `python3 docs/images/figures.py` 可重新生成中英文图表。脚本只依赖 Python 标准库，从[连接数采样](../bench/results/conns-2026-12-18/ladder.log)、[混合负载汇总](../bench/results/stress-2026-12-18/steady.csv)和[调度日志](../bench/results/stress-2026-12-18/runs.log)读取本轮数据。队列图和心跳诊断图单独维护。

## 改动后的检查

```bash
go test -tags sqlite_fts5 ./...
```

修改网关时检查 [schema](../gateway/protocol.schema.json) 和 Desktop 的生成类型。涉及交互行为时同步[双语文档站](https://github.com/ollupi/ollupi-docs)。性能结论必须能追到 [bench](../bench/) 中对应版本的结果。实验性 [RSI 设计](rsi.md) 单独维护。
