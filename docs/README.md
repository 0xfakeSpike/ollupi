# Ollupi 开发地图

先读[多用户调度、持久化和分片恢复的设计](https://0xfakespike.github.io/ollupi-docs/zh/intro/why)。[开发手记](https://0xfakespike.github.io/ollupi-docs/zh/journal/)按问题整理提交、测试与原始测量。

排查一条消息时，先拿到会话 ID 和轮次 ID。用同一身份重读会话，把“服务端有记录”和“客户端没收到通知”分开。以下路径从仓库根目录算起。

| 问题 | 先看哪里 | 检查什么 |
|---|---|---|
| 首条消息没发出去或重复出现 | [网关](../gateway/threads.go) → [创建会话](../app/threads.go) → [提交轮次](../app/turns.go) | UUID、请求键和提交事务，详见[生命周期](lifecycle.md) |
| 已写入却没有执行 | [事件流](event-flow.md) → [调度](../schedule/) | 当前轮次的等待条件、排队、用户上限和运行槽位 |
| 模型没有看到刚才的内容 | [模型请求](../run/model.go) → [窗口](../prompt/window.go) | 本次选取的记忆、已加载工具、摘要覆盖边界和新附件 |
| 工具卡住或审批意外 | [工具](../run/tools.go) → [策略](../policy/) → [环境](../environment/) | 策略判定、工具开始记录、设备连接与实际沙箱 |
| 重启后状态不符 | [存储架构](architecture.md) → [日志](../conversation/) → [SQLite](../store/sqlite/) | 已提交事件与投影、未完成工具是否有外部副作用 |
| 部署无法启动 | [运行手册](serve.md) → [启动配置](../cmd/ollupi/sandboxes.go) | 服务目录、部署库、默认提供者和密钥来源 |

## 改动后的检查

```bash
go test -tags sqlite_fts5 ./...
```

修改网关时检查 [schema](../gateway/protocol.schema.json) 和 Desktop 的生成类型。涉及交互行为时同步[双语文档站](https://github.com/0xfakeSpike/ollupi-docs)。性能结论必须能追到 [bench](../bench/) 中对应版本的结果。实验性 [RSI 设计](rsi.md) 单独维护。
