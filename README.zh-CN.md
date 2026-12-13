<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/0xfakeSpike/ollupi-desktop/main/assets/brand/logo-dark.svg">
    <img alt="Ollupi" src="https://raw.githubusercontent.com/0xfakeSpike/ollupi-desktop/main/assets/brand/logo.svg" width="240">
  </picture>
</h1>

[English](README.md) | [简体中文](README.zh-CN.md)

**Ollupi 是面向大规模云端 Agent 服务的 Go 运行时。** 会话可以持续数天，执行槽位只在推进工作时分配。一个分片上的用户共享执行池，各自的会话、子 Agent 和定时任务按同一套规则调度。

[运行时设计](https://0xfakespike.github.io/ollupi-docs/zh/intro/why) · [多用户实验](https://0xfakespike.github.io/ollupi-docs/zh/app/experiment) · [工程手记](https://0xfakespike.github.io/ollupi-docs/zh/journal/) · [Desktop 与 iOS 应用案例](https://0xfakespike.github.io/ollupi-docs/zh/app/clients)

## 云服务要解决的三个问题

- **长期会话的成本。** 会话日志存在 SQLite，等待审批或报告时归还槽位。引擎共享进程，命令和文件交给沙箱。
- **多用户争用。** 会话、在途模型请求和后台工具分别设限。一个用户的模型请求排队时，单用户槽位上限能给其他用户留下执行空间。
- **故障期间的副作用。** 先记录调用，再执行。恢复时明确报告结果未知的操作。分片接管用租约和写事务中的代次校验挡住旧持有者。

[单机模拟实验](bench/results/v0.35.19/README.md)中，50,000 个等待用户的会话对应 68.3 MiB 进程驻留内存。另一组 4,096 并发会话实验每秒完成 94 轮。两组均为 v0.35.19、8 核 Apple M1、16 GiB，每种负载一次。真实模型、历史长度和执行环境会改变结果。

## 选择接入方式

| 目标 | 从这里开始 | 完成标志 |
|---|---|---|
| 自己运行一台服务器 | [配置外部沙箱并启动网关](docs/serve.md) | Desktop 能连接、调用模型并读取工作区文件 |
| 在 Go 服务里管理 agent | [可运行示例](examples/quickstart/main.go) · [宿主指南](https://0xfakespike.github.io/ollupi-docs/zh/integrate/embed) | 从变更流收到唤醒，读回已结束的轮次 |
| 修改运行时 | [开发地图](docs/README.md) | 相关包和网关契约测试通过 |

## 一条消息怎样变成工作

1. **提交**。网关将请求交给 `app`。新会话可同时保存审批策略和首轮消息。后续发送和插话可带请求键，断线重试时复用。
2. **执行**。调度器从数据库读出可运行的会话。会话槽位、各模型的并发名额、后台工具池分别计数。定时任务到期向已有会话发消息，子 agent 在自己的会话里运行。
3. **等待**。审批、回答、设备调用和后台报告都能让出会话槽位。浏览器由连接的设备提供，文件和命令交给会话环境的沙箱。
4. **恢复**。重启后重新扫描可运行的工作。已开始却缺失结果的工具可能已经改变外部状态，引擎报告中断，不自动重放。重试前先检查实际结果。

![Ollupi 的写入、调度与执行路径](docs/images/architecture.svg)

## 从源码验证

需要 [go.mod](go.mod) 指定的 Go 工具链、CGO 和 C 编译器。SQLite 必须启用 FTS5。以下检查不需要模型密钥。

```bash
go test -tags sqlite_fts5 ./cmd/ollupi ./app ./gateway ./prompt
go build -tags sqlite_fts5 -o ./ollupi-server ./cmd/ollupi
```

启动独立服务还需要至少一个外部沙箱。模型目录初始为空，运营者可从 Desktop 添加模型。**持有网关密钥的人可以选择已有身份**。面向互不信任的用户时，在宿主或路由层做用户认证。部署库中的 API 密钥和沙箱 token 是明文，需限制读取权限。

## 评估与边界

[容量实验](bench/README.md)用模拟模型和工具测调度、资源和恢复。[v0.35.19 原始数据](bench/results/v0.35.19/README.md)记录当次机器与负载。评估真实任务完成情况看 [Terminal-Bench](eval/README.md)。从自身轨迹学习的 [RSI](docs/rsi.md) 属于实验工具。

[文档站](https://0xfakespike.github.io/ollupi-docs/zh/) · [MIT](LICENSE)
