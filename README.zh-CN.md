<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/ollupi/ollupi-docs/main/docs/public/logo/logo-dark.svg">
    <img alt="Ollupi" src="https://raw.githubusercontent.com/ollupi/ollupi-docs/main/docs/public/logo/logo.svg" width="240">
  </picture>
</h1>

[English](README.md) | [简体中文](README.zh-CN.md)

**Ollupi 是面向大规模云端 Agent 服务的 Go 运行时。** 会话可以持续数天，执行槽位只在推进工作时分配。一个分片上的用户共享执行池，各自的会话、子 Agent 和定时任务按同一套规则调度。

> **单机单分片维持 85,000 个空闲 WebSocket 连接，连续 180 秒零掉线。** [查看压测结果](#websocket-长连接压测)

[运行时设计](https://0xfakespike.github.io/ollupi-docs/zh/intro/why) · [多用户实验](https://0xfakespike.github.io/ollupi-docs/zh/app/experiment) · [工程手记](https://0xfakespike.github.io/ollupi-docs/zh/journal/) · [Desktop 与 iOS 应用案例](https://0xfakespike.github.io/ollupi-docs/zh/app/clients)

## 云服务要解决的三个问题

- **长期会话的成本。** 会话状态存在 SQLite，等待审批或报告时归还槽位。引擎共享进程，命令和文件交给沙箱。
- **多用户争用。** Agent 执行、模型请求和工具调用分别限流。等待模型的会话会让出执行槽位，但仍占用调度器的接管名额。
- **故障期间的副作用。** 先记录调用，再执行。恢复时明确报告结果未知的操作。分片接管用租约和写事务中的代次校验挡住旧持有者。

## WebSocket 长连接压测

![单分片在线连接增至 85,000 后连续 180 秒零掉线，90,000 档累计掉线 143 次](docs/images/bench-connections-zh.svg)

一台 Apple M6（32 GiB）同时运行客户端和网关。每个测试用户经本机回环直连，完成 JSON-RPC `initialize` 后计为在线。每档驻留 180 秒，保留每 30 秒一次的 Ping/Pong 心跳。测试未启用 TLS，驻留期间未提交对话或模拟流式输出。

| 目标连接数 | 结束在线数（客户端 / 网关） | 掉线次数 | 分片常驻内存 |
| ---: | ---: | ---: | ---: |
| 80,000 | 80,000 / 80,000 | 0 | 4.71 GiB |
| 85,000 | 85,000 / 85,000 | 0 | 4.82 GiB |
| 90,000 | 89,998 / 89,999 | 143 | 5.04 GiB |

90,000 档的 143 次掉线均由网关心跳超时触发，大部分连接随后恢复。另一次[业务消息测试](bench/results/v0.35.19/README.md#shards)在 64 条 WebSocket 连接上运行了 4,096 个会话。两组实验均未测量 85,000 个用户同时收发消息时的吞吐量。

[阶梯压测与心跳分析](bench/results/conns-2026-12-18/ladder.md) · [原始日志](bench/results/conns-2026-12-18/ladder.log)

## 异步调度压测

固定 32 个 Agent 槽位和 32 路模拟模型，并发会话从 128 增至 512，吞吐从 **38.5 增至 40.6 轮/秒**，整轮 P99 从 **3.5 增至 12.8 秒**。每轮包含 3 次模拟模型请求和 2 次前台工具调用。

![32 至 512 个并发会话的吞吐与整轮 P99 耗时](docs/images/bench-stress-capacity-zh.svg)

[2026-12-18 压测报告](bench/results/stress-2026-12-18/README.md) · [原始日志](bench/results/stress-2026-12-18/runs.log) · [历史基准](bench/README.md)

本次使用 `d1f258b` 源码快照和 Apple M6，直接调用 Host。另一次突发测试中，4,096 个会话各发一次模拟请求，无工具，20.4 秒完成。旧版 v0.35.19 在 Apple M1 上测的是多步混合负载，两次结果无法直接比较。

## 选择接入方式

| 目标 | 从这里开始 | 完成标志 |
|---|---|---|
| 自己运行一台服务器 | [配置外部沙箱并启动网关](docs/serve.md) | Desktop 能连接、调用模型并读取工作区文件 |
| 在 Go 服务里管理 agent | [可运行示例](examples/quickstart/main.go) · [宿主指南](https://0xfakespike.github.io/ollupi-docs/zh/integrate/embed) | 从变更流收到唤醒，读回已结束的轮次 |
| 修改运行时 | [开发地图](docs/README.md) | 相关包和网关契约测试通过 |

## 一条消息怎样变成工作

1. **提交**。网关将请求交给 `app`。新会话可同时保存审批策略和首轮消息。后续发送和插话可带请求键，断线重试时复用。
2. **执行**。调度器从数据库读出可运行的会话。Agent 槽位、各模型的并发名额和前后台共享的工具槽位分别计数。定时任务到期向已有会话发消息，子 agent 在自己的会话里运行。
3. **等待**。审批、回答、设备调用和后台报告都能让出会话槽位。浏览器由连接的设备提供，文件和命令交给会话环境的沙箱。
4. **恢复**。重启后重新扫描可运行的工作。已开始却缺失结果的工具可能已经改变外部状态，引擎报告中断，不自动重放。重试前先检查实际结果。

![单分片架构图。网关通过 app 提交消息，Feed 唤醒会话和工具调度器。模型和工具分别申请名额，结果写回 SQLite。](docs/images/message-path-zh.svg)

[查看各组件与订阅关系](docs/images/architecture.svg) · [逐步跟踪一轮对话](docs/event-flow.md#一轮对话)

## 从源码验证

需要 [go.mod](go.mod) 指定的 Go 工具链、CGO 和 C 编译器。SQLite 必须启用 FTS5。以下检查不需要模型密钥。

```bash
go test -tags sqlite_fts5 ./cmd/ollupi ./app ./gateway ./prompt
go build -tags sqlite_fts5 -o ./ollupi-server ./cmd/ollupi
```

启动独立服务还需要至少一个外部沙箱。模型目录初始为空，运营者可从 Desktop 添加模型。**持有网关密钥的人可以选择已有身份**。面向互不信任的用户时，在宿主或路由层做用户认证。部署库中的 API 密钥和沙箱 token 是明文，需限制读取权限。

## 评估与边界

[容量实验](bench/README.md)用模拟模型和工具测调度、资源和恢复。[多用户等待实验](bench/results/stress-2026-12-18/README.md#多用户等待)展示了共享接管上限的影响。评估真实任务完成情况看 [Terminal-Bench](eval/README.md)。从自身轨迹学习的 [RSI](docs/rsi.md) 属于实验工具。

[文档站](https://0xfakespike.github.io/ollupi-docs/zh/) · [Desktop](https://github.com/ollupi/ollupi-desktop) · [iOS](https://github.com/ollupi/ollupi-ios) · [MIT](LICENSE)
