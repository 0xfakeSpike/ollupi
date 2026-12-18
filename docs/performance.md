# Ollupi 性能评测

| 要回答的问题 | 固定条件 | 首先检查 | 再比较 |
|---|---|---|---|
| [连接容量](../bench/README.md#websocket-connection-capacity) · 单个分片能维持多少空闲连接 | 客户端与网关位置、路由、端口、准入、握手并发与驻留时长 | 两端在线数、掉线、拒绝、重连失败 | 心跳延迟、关闭原因、分片与客户端各自的 RSS 和文件描述符 |
| [运行时性能](../bench/README.md) · 同一台机器能承载多少工作 | 硬件、模拟模型与工具延迟、配额、负载和数据库起点 | 完成数、失败、429、饥饿或丢任务 | 吞吐量、首次请求等待、整轮 P95/P99、CPU、RSS、数据库读写 |
| [Agent 效率](../eval/README.md) · 完成同一组任务要花多少工作 | 真实模型、任务、验证器、重试次数、预算、沙箱和缓存条件 | 有效验证覆盖率、通过率、逐题回退 | 每次通过分摊的 token、模型响应、工具调用和执行时间 |

调度、槽位、SQLite 改动先跑 bench。提示词、工具披露、上下文压缩、子 Agent 策略改动先跑 eval。跨两条线的改动分别报告结果。单路推理的本地 Qwen4 可以串行评测任务质量和消耗，模拟供应商可独立控制运行时压测的并发上限。

## 如何判读长连接压测

[2026-12-18 单分片直连实验](../bench/results/conns-2026-12-18/ladder.md)在同一台 Apple M6 上运行客户端和网关，每个测试用户经本机回环建立一个 WebSocket 连接。初始化成功后才计为在线。85,000 档驻留 180 秒，两端结束时均有 85,000 个连接，期间无掉线。分片进程的常驻内存为 4,937.1 MiB，压测客户端另占 2,338.3 MiB。

![单分片在线连接增至 85,000 后连续 180 秒零掉线，90,000 档累计掉线 143 次](images/bench-connections-zh.svg)

[连接压测客户端](../bench/conns.go)完成 JSON-RPC `initialize` 后进入读取循环。网关每 30 秒发出 Ping，客户端自动回 Pong。客户端会读取收到的其他帧，但没有持续发送业务请求，也没有统计应用消息字节数。

核对[原始日志](../bench/results/conns-2026-12-18/ladder.log)时，先看每档的 `live`、`server_live` 和 `idle_drops`。重连成功会恢复在线数，期间的掉线仍计入事件总数。90,000 档结束时客户端只差 2 个连接，但驻留期间发生了 143 次掉线。清理前网关的 `closed.ping_timeout` 同样为 143。分析时排除 `teardown` 之后的主动关闭。

## 如何判读业务吞吐量

| 实验 | 负载与路径 | 可核对的结果 |
| --- | --- | --- |
| [空闲长连接](../bench/results/conns-2026-12-18/ladder.md) | M6，同机直连网关，无 TLS 或模型推理 | 85,000 条连接驻留 180 秒，零掉线 |
| [v0.35.19 分片直连](../bench/results/v0.35.19/shards.txt) | M1，64 条 WebSocket 连接，每条承载 64 个会话，使用模拟模型和工具 | 4,096 个会话各执行 3 轮，完成 12,288 轮，失败 0 轮，吞吐 95.1 轮/秒 |
| [异步调度](../bench/README.md#asynchronous-scheduling) | M6，直接调用 Host，绕过网关，32 路模拟模型 | 512 个会话时吞吐 40.6 轮/秒，整轮 P99 为 12.8 秒 |

[分片压测客户端](../bench/shards.go)经 WebSocket 发送 `thread/start` 和 `turn/start`，并读取 `turn/changed` 通知来确认轮次结束。每轮会产生多条消息。上述测量无法推算 85,000 条连接同时收发业务消息时的带宽、延迟或掉线率。

## 重现

从仓库根目录运行。第一条是小规模回归检查，完整负载参数见 [bench 实验](../bench/README.md)。后两条只读取已归档的指标。

```sh
go test -tags sqlite_fts5 ./bench
python3 eval/efficiency.py eval/results/2026-12-13-qwen4/offline.json
python3 eval/efficiency.py eval/results/2026-12-13-terminal-bench/progress.json
```

新任务按 [eval 运行说明](../eval/README.md) 完成后，用 `python3 eval/report.py --job JOB_NAME --export metrics.json` 导出，再运行 `python3 eval/efficiency.py metrics.json`。同一任务多次尝试按次计数。多份文件独立报告，比较前核对任务集合和每题尝试次数。

## 每次通过的消耗

`tokens/pass = 所有已验证尝试的 (输入 + 输出) 之和 ÷ 通过次数`。失败尝试也计入分子。缓存命中已包含在输入中，另列未命中输入和输出。这个指标衡量记录的 token 量，折算费用需要供应商价格。响应数按已记录的模型响应计，无法覆盖没有响应的网络重试。时间按各次 Agent 执行秒数相加，不能据此推导并发吞吐量。

- 缺少验证的尝试单列数量和可见消耗。通过数为零、已验证尝试的成本不全或统计范围混用时，每次通过的消耗显示为 `n/a`。
- 新版 eval 在任务结束时沿工具启动记录汇总主线程和子线程，单独保存到 `cost.tree`，包含压缩响应。未结束的子线程、读取失败或有响应但缺少输入用量均标为不完整。原有 `cost` 字段保留主线程口径，旧版响应数按可见条目的响应 ID 去重。两种口径不能直接比较。
- [12 月 13 日 Terminal-Bench 快照](../eval/results/2026-12-13-terminal-bench/progress.json) 的主线程记录中，68 次已验证尝试通过 27 次，共 26,879,876 token，失败占 19,249,432（71.6%）。另有 11 次未验证。应结合轨迹检查失败原因，不能把所有失败消耗都视为可节省的开销。

## 工具披露与缓存

[工具选择](../prompt/tools.go)以[可用输入预算](../pkg/llm/limits.go)为基准。所有可见工具定义（去掉 `load_tools`）估算不超过 `max(256, 10% × 可用输入)` 时一次发送。超出后保留角色核心工具和 `load_tools`，其余工具在 System 中列名，加载后再提供定义。缺少加载器或角色没有核心集合时保留全部工具。

[Skill 目录](../prompt/system.go)按名称和描述列出，预算为 `max(256, 4% × 可用输入)`。正文按需激活。任务内即使没有安装新 Skill，调用 `load_tools` 也可能改变后续请求的 Tools 和 System。

比较披露策略时固定模型、上下文和任务，只改变工具策略。分别记录首轮定义大小、前缀变化、缓存命中输入、额外加载轮次和最终通过率。前缀相同只说明具备复用条件，实际命中看供应商返回的用量。

## 单轮多次工具调用的写入量

同一轮内模拟 100 次模型响应。每次用三个事务分别提交模型响应和工具调用、工具启动、4 KiB 工具结果。模型每次使用 1,000 个输入 token 和 100 个输出 token。轮次入队后开始计数，测量结束时轮次仍在运行。用 SQLite 临时触发器统计每次更新的 `length(CAST(new.body AS BLOB))`，并比较新旧正文。

| 指标 | 迁移前（v46） | 四表实现（v48） |
|---|---:|---:|
| 更新 `turns` 的次数 | 300 | 100 |
| 其中正文没有变化的次数 | 200 | 0 |
| 累计写入的轮次 JSON 字节数 | 4,351,152 | 24,784 |
| 最后一次写入的轮次 JSON 字节数 | 28,465 | 250 |

这里仅统计 `turns.body` 的逻辑字节数。时间戳长度可能带来少量波动。表中没有计入条目、响应、索引和 WAL，不能直接据此推断磁盘写入量或吞吐提升。回归测试 [TestTurnHeaderWritesAndResponseHistory](../store/sqlite/responses_test.go) 同时检查工具事件和零用量响应不会重写轮次，重启、分页和重试仍能取得响应明细。

### 条目索引

在 v48 测试库上用 `EXPLAIN QUERY PLAN` 核对各类查询，保留以下 13 个显式索引。前两个覆盖所有条目，其余 11 个只索引满足条件的条目。

| 查询 | 索引 |
|---|---|
| 会话分页、按轮次读取 | `items_thread_seq`、`items_turn_seq` |
| 按工具名查调用、检查用户附件、定位压缩边界 | `items_calls`、`messages_with_files`、`items_checkpoints` |
| 定位后台调用、按排队时间取任务 | `items_task_id`、`items_task_queue` |
| 压缩后找回用户请求、记忆、设备、会话授权、产物和已加载工具 | `prompt_users`、`prompt_memories`、`prompt_devices`、`prompt_grants`、`prompt_artifacts`、`prompt_loads` |

这些查询计划说明索引有对应的读取路径。评估是否删减索引，还需要对比实际负载下的查询频率、写入开销和数据库体积。
