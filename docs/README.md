# Ollupi 开发地图

[双语文档站](https://ollupi.app/zh/architecture/) · [English](https://ollupi.app/architecture/) · [文档源码](https://github.com/ollupi/ollupi-docs) · [开发手记](https://ollupi.app/zh/journal/)

排查消息时，先用同一身份重读会话，记录会话 ID 和轮次 ID。确认服务端已提交后，再查客户端通知和调度状态。

| 问题 | 阅读入口 | 源码与记录 |
|---|---|---|
| 首次发送、插话和重连 | [事件流](https://ollupi.app/zh/engine/event-flow) · [生命周期约束](lifecycle.md) | [网关](../gateway/threads.go) · [会话](../app/threads.go) · [轮次](../app/turns.go) |
| 消息已写入却没执行 | [调度粒度与隔离](https://ollupi.app/zh/engine/scheduling) · [多用户实测](https://ollupi.app/zh/runtime#cohorts) | [调度器](../schedule/) · [容量和限额](../host/host.go) |
| 上下文、权限和工具 | [上下文](https://ollupi.app/zh/engine/context) · [工具系统](https://ollupi.app/zh/engine/tools) | [请求](../run/model.go) · [窗口](../prompt/window.go) · [调用](../run/tools.go) · [策略](../policy/) |
| 子任务与报告 | [计划与派发](https://ollupi.app/zh/engine/delegation) · [本地实施记录](plan.md) | [计划校验](../run/plan.go) · [结束与报告](../run/end.go) |
| 重启后状态不符 | [引擎架构](https://ollupi.app/zh/engine/architecture) · [持久化与恢复](https://ollupi.app/zh/engine/persistence) | [会话状态](../conversation/) · [SQLite](../store/sqlite/) |
| 网关启动失败 | [服务参数](https://ollupi.app/zh/operate/serve) · [执行环境](https://ollupi.app/zh/operate/providers) | [启动配置](../cmd/ollupi/sandboxes.go) · [launchd 示例](../examples/launchd/) |
| 复现评测 | [评测方法](https://ollupi.app/zh/benchmarks/method) · [评测总览](https://ollupi.app/zh/eval/) | [运行时压测](../bench/README.md) · [任务评测](../eval/README.md) |

## 修改后检查

在引擎根目录执行 `go test -tags sqlite_fts5 ./...`。修改网关时核对 [schema](../gateway/protocol.schema.json) 和客户端生成类型。压测命令和[原始结果](../bench/results/)随引擎版本保存。共享图片由 [ollupi-docs](https://github.com/ollupi/ollupi-docs#figures) 生成并发布，更新图表时请在文档仓库运行 `pnpm figures:engine`。

公开说明在 [ollupi-docs](https://github.com/ollupi/ollupi-docs) 的 `docs/zh` 与 `docs/en` 同步更新。[设计评审与实验草案](https://github.com/ollupi/ollupi-docs/tree/main/notes/design)单独维护。
