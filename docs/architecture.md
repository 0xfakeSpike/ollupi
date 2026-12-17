# 架构简图

一句话：运行时和应用状态的改动都经 `store.Update` 写进 SQLite；提交后 store 把变化发到总线 `store.Feed` 上，订阅方听到后回 store 读，再做自己的事。

![架构：一条写路径，一条总线，一个进程承载所有会话](images/architecture.svg)

- **写**：运行时和应用状态的变化都在 `store.Update` 的一个事务里写下。会话的变化是向日志追加记录，每条先过 `conversation.Check`；资源（设置、工作区、技能、模型目录……）整行替换。用户与会话状态在 `data/store.sqlite`，模型目录在同一连接附加的 `data/deployment.sqlite`，所以改模型目录仍与它的 `seq` 和通知一起提交。
- **读**：会话的视图（`conversation.View`）由同一组纯函数从日志折叠出来；`turns`、`items` 表和 `threads` 的状态列只是它的物化。读走四条只读连接，不等写。
- **通知**：提交后，这次改了什么作为事件放上 feed，同一次提交共用一个 `seq`。订阅方只把事件当唤醒信号，回 store 读当前状态，所以漏一个、多一个都无害。写的一方不通知任何人。

`deployment.sqlite` 还保存启动时读取的沙箱连接（`sandbox_endpoints`）。它们是部署配置，不经会话 feed；独立服务在下次启动时装配对应的 Provider。数据库中的模型 API key 和沙箱 token 都是明文，因此文件必须是普通文件且权限不能宽于 `0600`。

[开发地图](README.md)按排查问题列出了入口。事件谁写谁听、一轮怎么走、约定见 [event-flow.md](event-flow.md)；工作区、会话、轮次、条目的状态见 [lifecycle.md](lifecycle.md)。使用、部署与接入请看[文档站](https://0xfakespike.github.io/ollupi-docs/zh/)。

## 工作在哪里排队

总线只是广播，不保存工作。队列分两种：只排先后的（蓝色：每条连接的收件箱、写队列、总线的事件队列），和放工作的（紫色：SQLite 里的轮次队列和后台任务队列、每条连接的发件箱）。

![队列和总线](images/queues.svg)

槽位和模型的并发名额只限个数，不排序，也不保存工作；沙箱只是执行的地方，本身不排队。两个调度器的唤醒信号是容量为 1 的 channel，醒来后回 SQLite 读整个队列，所以漏掉事件也不会漏掉工作。

## 运行时边界

- `schedule/policy.go` 集中决定队列排序、取候选的次数与数量、用户限额、去重和最终选择。当前策略优先主会话，后台任务按创建时间排序。每次最多读取一个与总槽位数等大的候选窗口，同一用户占满窗口时可能留下空槽。改公平算法时先改这里和 `schedule/policy_test.go`。
- `Scheduler` 负责唤醒、取消、执行和同步。查询前在锁内复制运行中的任务，释放锁后读取候选，再持锁按最新运行状态选取和启动。已取消但仍在退出的任务继续占用槽位。SQLite 执行过滤和排序，最后应用数量限制。
- `WorkingView` 读取所有未结束轮次的条目和模型响应，并保留最近一个已结束轮次的头信息。写入路径 `Advance` 与 `Append` 共用校验和投影，后者仍返回完整视图。审批、回答、中断、设备请求和回报、定时任务排队检查都使用执行视图。请求去重和历史图片检查单独查索引。模型上下文、设备选择和会话级授权仍可读取完整历史。
- Hub 的 `read_conversation` 先按轮次倒序取最近 N 轮，再按时间正序返回消息和报告，排队轮次也计入。历史工具输出按会话和条目 ID 查询。数据库迁移 `0042` 为旧附件回填 `attachment_refs`，新附件在条目写入事务中登记。索引只保存定位信息，文件仍由原有附件存储管理。
- `host/builtins.go` 组装工具，`host` 向运行时注入 `products.Profile`。`products/hub` 负责协调角色、当前会话和首次发送的重试绑定。`products/radar` 负责扫描角色、本地模型选择、原帖入库、项目分发和审查归档。分发与项目首轮共用写事务，归档与正常完成共用写事务。
- `app` 通过 `products.ForWorkspace` 选择工作区策略，通过 `products.DeviceResult` 处理设备结果。通用会话工具只提供查询和轨迹读取。`tool/builtin/radar.Reviews` 在宿主装配时增加 `archive_self`，其提供方仍为 `conversations`。Go 代码从 `products/hub` 和 `products/radar` 引用各自专用的工具名常量。
- 通用运行时和它的单元测试须能在没有产品包时独立运行。跨层测试放在产品或应用侧。`products/boundary_test.go` 检查运行时源码和测试的依赖，防止反向导入。
- Go 接入方使用 `products.Names`、`products.RoleOf` 和 `products.Having` 查询完整应用角色。仅使用 `agent` 时获得通用角色。直接构造 Runner 的应用通过 `run.Deployment.Profile` 安装产品策略。历史发送者的 `radar` JSON 键保持兼容，Go 字段为 `Sender.Review`。

## 各部分做什么

| 部分 | 包 | 职责 |
|---|---|---|
| 接入 | `gateway`、`pkg/jsonrpc`、`pkg/wshub`、`auth` | 认证连接（用户，或运营者）；把请求交给 app；把事件推给客户端，等审批或回答时向客户端发请求。附件、上传、工作区文件、终端走同一地址上的 HTTP 路径，认证和分片准入与 WebSocket 相同 |
| 命令 | `app` | 校验后在一个事务里改状态：开会话、发消息、审批、回答、打断、交接、改设置和资源；工作区的文件、git 和终端 |
| 存储 | `store`、`store/sqlite`、`conversation` | 唯一写路径（写队列和一个写协程）；会话是只追加的日志；提交后按 seq 发事件 |
| 调度 | `schedule` | 听到"可运行"就在槽位里起一次运行；后台任务另有一组槽位 |
| 执行 | `run`、`agent`、`prompt` | 读视图，`agent.Next` 决定下一步（调模型、跑工具、结束或等待），结果写回日志；要等人时就返回、让出槽位。每次调模型前，它要发的东西（系统提示词分段、消息、工具）记进 `prompt_calls`，每段只存一次，以便事后看模型当时看到了什么 |
| 模型 | `host`、`pkg/llm` | 部署的模型目录存在 `deployment.sqlite`，由运营者修改，用户在里面选；目录变了，宿主换掉变了的客户端 |
| 工具 | `tool`、`tool/builtin/*`、`tool/mcp`、`policy`、`environment`、`pkg/sandbox` | 权限按部署、用户、工作区、会话四层判定；命令和文件在会话记录的执行环境中运行，GitHub 项目先解析为该环境里的受管检出 |
| 后台 | `cron`、`extract`、`usage` | 定时任务到点发消息；轮次结束后学记忆；补用量记录 |
| 装配 | `host` | 打开 store，把上面这些接起来、一起运行 |
| 分片（可选） | `shard`、`router`、`catalog` | 多台机器时用租约占分片，router 按用户选分片 |
