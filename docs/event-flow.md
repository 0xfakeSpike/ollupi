# 事件流

写路径、读路径和通知的总述见 [architecture.md](architecture.md)。本页讲事件本身：三个让引擎转起来的环、一轮在总线上怎么走、谁听什么，以及写入方和订阅方都要守的约定。Feed 在提交后通知订阅方哪些状态已变化。断线或重启后，订阅方从 SQLite 读取当前状态。

代码在 [store/feed.go](../store/feed.go)、[store/sqlite/sqlite.go](../store/sqlite/sqlite.go)、[schedule/](../schedule/)、[run/](../run/)。

## 三个环

这三个环让引擎自己转起来：

- **会话环**从会话状态提交开始。线程调度器根据会话头更新就绪队列，取得槽位后调用 `Execution.Advance`。审批、回答、子 agent 汇报和后台任务汇报都可以让会话恢复运行。
- **工具调度器**同时接收前台调用和后台任务。前台调用通过内存交接，执行后按顺序提交 `ToolResult` 等记录。后台任务由 `TaskLaunched` 入队，执行后通过 `TaskReported` 报告给原轮次。
- **记忆环**：轮次结束 → 按用户排队 → 空闲时分段提取候选、对照原文复核 → 同一事务保存记忆和队列进度 → `memory/changed` 发给客户端。

## 一轮对话

下图从已有会话的 `turn/start` 开始，中间等一次审批。草稿的首条消息可由 `thread/start` 一次提交，区别见[首条消息和断线恢复](lifecycle.md#首条消息和断线恢复)。

```mermaid
sequenceDiagram
  autonumber
  participant C as 客户端
  participant G as gateway
  participant A as app
  participant S as store + feed
  participant Q as 线程调度器
  participant R as Runner
  participant T as 工具调度器
  participant M as 模型 / 工具

  C->>G: turn/start
  G->>A: Send
  A->>S: Update：TurnQueued + UserMessage
  S-->>G: Change(seq)
  G-->>C: thread/changed · turn/changed · item/changed
  S-->>Q: 会话头 Runnable → 更新就绪队列
  Q->>Q: 按槽位和用户限额选择会话
  Q->>R: Advance(thread, turn)

  loop 每一步由 agent.Next 决定
    R->>S: Read：WorkingView
    alt CallModel
      R->>R: 在 Agent 槽位准备工作区、启动快照和工具集
      R-->>Q: 交还 Agent 槽位，保留会话执行权
      Q->>R: 取得连接名额后调用 Infer
      R->>S: 重查当前轮次和动作，读取 PromptView 并记录提示词
      R->>M: 流式请求
      M-->>R: 增量
      R-->>G: Delta（进事件队列，排在之前的提交后面）
      G-->>C: item/delta
      R-->>Q: Chat 返回后释放连接名额
      R->>S: Update：ModelResponded + AgentMessage + ToolCall / ApprovalAsked
      S-->>G: Change → item/changed；条目等审批时发 approval 请求
      R->>R: Settle 处理完成或等待状态
      Q->>R: 需要继续决策时重新取得 Agent 槽位并调用 Advance
    else RunTools（前台）
      R-->>T: 提交本组调用，按调用分配工具槽位
      R-->>Q: 交还 Agent 槽位
      T->>S: 每个调用取得名额后写 ToolStarted
      T->>M: Invoke（可并行的只读调用）
      T->>S: 最后一个调用提交整组有序的结果或 InputAsked 等记录
      T-->>Q: 通知会话继续决策或进入等待
    else RunTools（后台）
      R->>S: 提交 ToolStarted、TaskLaunched 和启动回执，标记发起调用的 Item
      S-->>T: TaskLaunched → 加入后台队列
      T->>M: Runner.Task 取得名额并登记开始后执行
      T->>S: 提交 TaskReported 并清除 Item 上的排队信息
    end
  end
  Note over R: agent.Next 返回 Wait → 交还槽位和会话执行权

  C->>G: 审批应答
  G->>A: Decide
  A->>S: Update：Decided
  S-->>Q: 又可运行 → 唤醒 → 再次调用 Advance
  Note over R: RunTools → CallModel → …… → Finish
  R->>S: Update：TurnEnded
  S-->>Q: TurnEnded → 停掉这个会话的运行，唤醒排队的下一轮
  S-->>G: turn/changed(completed)
```

要点：

- 模型和前台工具排队、执行期间，调度器保留当前会话的执行权。等待审批、用户回答和子 agent 汇报时，调度器同时释放执行权和槽位。
- 排队时提交的插话会进入取到连接名额后构造的请求。推理中收到插话时，提交事务会丢弃旧回答及工具调用，保留已知用量。模型结果一旦提交，重启后会从下一步继续。提交前重启可能再次调用模型。
- 插话事务会取消尚在等设备描述的调用。设备描述已返回时，运行时会在申请审批和发送执行请求的事务内复查插话。已经发送执行请求的调用保留实际回报。
- `Interrupt` 在事务里写入 `TurnEnded`，调度器按会话和轮次 ID 取消对应的运行，包括模型和前台工具。后台任务通过对应的 `TaskReported` 取消。
- 调度器处理超时时，会在写事务里复查当前轮次。有效的最终回答按正常完成处理，等待审批、输入、设备或报告的轮次继续等待。其余超时轮次写入 `TurnEnded(failed)`，后台任务超时写入 `TaskReported(error)`。

## 子 agent 与后台任务

两者都是工具调用的异步分支。启动和汇报都是一次事务同时写两处，所以两边的事件共用一个 seq。

```mermaid
flowchart TB
  subgraph child["子 agent"]
    direction TB
    c1["父 Run：工具返回 Launch"]
    c2["一个事务<br/>CreateThread(子)<br/>子：TurnQueued + UserMessage<br/>父：ChildLaunched + ToolResult"]
    c3["线程调度器<br/>子会话可运行 → 起子 Run"]
    c4["子 Run 运行，直到 Finish"]
    c5["一个事务 run.End<br/>子：TurnEnded<br/>父：ChildReported"]
    c6["父会话不再等汇报 → 可运行<br/>线程调度器起父 Run"]
    c1 --> c2 --> c3 --> c4 --> c5 --> c6
  end

  subgraph task["后台任务"]
    direction TB
    k1["父 Run：工具声明在后台跑"]
    k2["一个事务标记发起调用的 Item<br/>ToolStarted + TaskLaunched + ToolResult"]
    k3["任务调度器<br/>TaskLaunched → 入队 → 起 Runner.Task"]
    k4["StartTask → Invoke"]
    k5["一个事务提交 TaskReported<br/>清除排队信息，保留原 Item"]
    k6["会话可运行 → 线程调度器起 Run"]
    k1 --> k2 --> k3 --> k4 --> k5 --> k6
  end

  halt["父轮次提前结束（失败或被打断）<br/>同一事务里 run.End 递归：<br/>还在跑的子会话写 TurnEnded(interrupted)<br/>还在跑的任务写 TaskReported(error)"]
  halt -. "TurnEnded → 线程调度器取消子 Run" .-> c4
  halt -. "TaskReported → 任务调度器取消任务" .-> k4
```

## 谁听什么

| 提交里出现的 | 订阅方 | 反应 |
|---|---|---|
| 任何 `Change` | gateway | `thread/changed`，加上变了的 `turn/changed`、`item/changed`，都带 seq；条目在等审批或回答时，向客户端发请求 |
| `Change` 的会话头 `Runnable` 为真 | 线程调度器 | 更新就绪队列或记录当前执行者的后继轮次 |
| `Change` 含 `TurnEnded`，或会话被删 | 线程调度器 | 取消这个会话正在跑的 Run |
| `Change` 含 `TaskLaunched` | 任务调度器 | 加入后台队列，按限额启动 |
| `Change` 含 `TaskReported`，或会话被删 | 任务调度器 | 取消对应的任务 |
| `Change` 含 `TurnEnded` | 记忆抽取 | 这个用户标脏，稍后读它结束的轮次 |
| `Change` 含 `ModelResponded` | 用量记录 | 按会话扫描 `responses`，用会话和序号补齐缺失的用量行 |
| `Owned.MCPServer` / `MCPServerDeleted` | MCP 连接 | 关掉这个用户的连接，下次取工具时重连 |
| `Owned.CronJob` / `CronJobDeleted` | 定时任务 | 醒来提交到期的任务，再按最早的下次运行时间重定闹钟 |
| `Owned.Catalog`（不带用户） | host 的模型集合 | 换掉变了的模型客户端，没变的保留 |
| `Owned.Catalog`（不带用户） | gateway | 运营者的连接发 `catalog/changed`（含 key），每条连接发 `model/changed` |
| `Owned.User`（不带用户） | gateway | 运营者的连接和这个用户自己的连接发 `user/changed` |
| 其他 `Owned` | gateway | `settings/changed`、`workspace/changed`、`environment/changed`、`mcpServer/changed`、`cron/changed`、`memory/changed`、`todo/changed`、`skill/changed` |
| `Delta` | gateway | `item/delta` |

`Change` 来自会话的写入：`Append`、`Advance`、`CreateThread`、`UpdateThread`、`DeleteThread`。`Owned` 来自用户资源的写入：设置、工作区、执行环境、MCP 服务器、定时任务、记忆、待办、技能；模型目录（`SetCatalog`）和用户（`CreateUser`、`SetUserName`）的事件不带用户，每个订阅方都收到。`EnsureUser`、`SetMemoryState`、`PutUsage`、`PutPrompt`、`PutPresence`、`StartTask` 不发事件。后台调用通过 `TaskLaunched` 和 `TaskReported` 通知调度器。调用者上下文只保留在待处理的 Item 上，不会随事件通知发送。

## 约定

- **一个命令的改动在一个事务里提交。** 订阅方看到的每次提交都是完整的一步，不会看到做了一半的状态。比如中枢把工作交出去（`app.HandOff`）：新会话、第一条消息、待办的链接在同一次提交里出现，被拒绝时一样都不留下。
- **SQLite 保存可恢复的工作。** 调度器先订阅 Feed，再读取同一快照中的 `seq` 和可运行会话或后台任务，忽略快照已覆盖的通知。正常运行时消费增量变更。工作超过内存窗口时，在就绪队列降到一半且有接管余量时从 SQLite 补充，已接管的工作继续推进。事件 channel 满时，Feed 回调标记需要重读快照并立即返回。执行协程交接工作时等待通道可写或停机。抽取和用量仍通过 `EndedTurns` 和 `MissingUsage` 补齐工作。
- **事件按 seq 的顺序发出，靠队列而不是锁。** `store.Update` 把事务放进写队列，由一个写协程逐个执行；它提交一次，就把这次的事件放进 `store.Feed` 的事件队列，由一个分发协程按入队顺序调用订阅函数。只有写协程往里放提交的事件，所以事件天然按 seq 排好。写协程放完就去执行下一个事务，不等订阅函数；`Update` 自己要等到这次的事件发完才返回，所以调用方返回后，订阅方（比如客户端的出站队列）已经收到了。读走另外几个只读连接（WAL 下各读各的快照），不进写队列。
- **订阅函数不能阻塞。** 所有订阅函数都在同一个分发协程上调用：一个卡住，后面的事件都发不出去；事件队列积满后写协程也会停下。订阅函数只能记下要做的事、唤醒自己的循环，不能在里面调 `store.Update`（它要等这个分发协程，会死锁）。gateway 的出站队列有上限，客户端读得太慢就断开它。
- **Delta 不落库，但和提交排在同一个事件队列里。** 它没有 seq，断线期间的增量会丢，重连后用 `thread/read` 拿完整条目；在线时，它不会抢在之前的提交前面发出。
- **Delta 只有一种通知 `item/delta`，带 `type`（`agentMessage` 或 `reasoning`，和 `item/changed` 里条目的 `type` 一样），客户端在条目落库前就知道怎么显示它。**
- **Delta 带 `offset`，客户端按它拼，`item/changed` 说了算。** `offset` 是这段增量在条目最终文本里的起点，单位是 UTF-16 码元（和 JS 字符串的 `length` 一致）。客户端的规则：
  - `offset` 不超过本地已有长度时，截到 `offset` 再接上这段；
  - `offset` 超过本地长度，说明中间漏了，丢掉这段，等 `item/changed`；
  - 收到这个条目的 `item/changed` 后，以其中的完整文本为准，之后再来的增量全部丢掉。

  这样重复、迟到、重连后重读都不会拼错。一次模型回调里同时有思考和正文时，会发成两条增量，各带各的 `offset`。
- **请求和响应不走 feed。** `thread/list`、`thread/read` 这类读接口直接读 store；`error` 通知由 gateway 直接发。
- **读结果和通知按 seq 合并。** 读接口在只读连接的一个快照上读，回复放进出站队列之前，分发协程可能已经把之后一次提交的通知放进去了，所以客户端可能先收到通知、后收到更旧的读结果。为此，客户端拿来做镜像的读结果（`thread/list`、`thread/read`、`thread/resume`、`workspace/list`、`environment/list`、`cron/list`、`mcpServer/list`、`memory/list`、`todo/list`、`settings/read`）都带上 `seq`，它是同一个读事务里最后一次提交的 seq；所有 `*/changed` 通知都带上自己那次提交的 seq。客户端的规则：
  - 读请求在途时，把相关的通知先存下来；
  - 回复到了，用读结果替换本地镜像，然后只应用存下的通知里 seq 比读结果大的；
  - 之后通知按 seq 顺序到达，seq 不超过读结果的直接丢掉。

  写接口的返回值不带 seq：`Update` 返回之前通知已经进了出站队列，镜像应以通知为准，不要应用写结果。
- **模型目录是部署的，用户的选择在设置里。** `Tx.SetCatalog` 整份替换 `deployment.sqlite` 中的 `providers` 和 `provider_models`。已经在调模型的轮次用原来的客户端跑完。用户选哪个模型开新会话、哪个模型学记忆，存在 `store.sqlite` 的 `Settings.Model`、`Settings.LearnModel`，照常经事务提交、以 `settings/changed` 通知。记忆抽取每次处理一个用户时都重新读它的设置，不需要监听设置的变化。
- **只有这几处由时间驱动：** 定时任务按最早的下次运行时间定闹钟，最长一分钟醒一次核对时钟（Go 的计时器不计电脑睡眠的时间，归档的会话恢复时也没有定时任务事件）；记忆整理逐段调度、遇前台请求让出模型、失败按任务重试，用量失败后定时重试；shard 定时续租；wshub 定时 ping。
