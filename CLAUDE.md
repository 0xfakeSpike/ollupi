# CLAUDE.md

## 文档

本仓库的开发入口是 [docs/README.md](docs/README.md)。云端 Agent 运行时的设计、实验和开发手记在双语站的 `intro/why`、`benchmarks/`、`journal/`。新手记附提交、测试和已知边界。调度、事件、工具、服务和评测方法的双语正文与调度插图在 [ollupi-docs](https://github.com/ollupi/ollupi-docs)（中文在 `docs/zh/engine/`，英文在 `docs/en/engine/`），描述的版本记在它的 `docs/.vitepress/engine.json`。设计评审稿归入该仓库的 `notes/design/`。改动下面这些时，在提交说明里写清楚行为变了什么，好让文档跟上：

- 权限判定和审批策略：`policy`，以及 `run` 里对每个调用的判定
- 沙箱规则和 `Box` 接口：`pkg/sandbox`
- 协议：`gateway/protocol.go`（会改变 `protocol.schema.json` 的 sha256）
- `host.Config`（`host`）的字段和 `schedule.New`（`schedule`）的参数，以及它们的默认值
- 会话日志的记录种类（`conversation.EntryKind`）和轮次等待的取值（`conversation.Wait`）：`conversation`
- 工具声明的字段，比如 `Background`：`tool.Spec`（`tool`）和 `kit.Spec`（`tool/kit`）
- `bench` 的实验和数字：`bench/README.md` 里的结论要能对应到原始输出
