# 工作区、会话、轮次、条目

引擎里用户看得见的状态由四个概念组成：工作区（workspace）装着会话（thread），会话由一个个轮次（turn）组成，轮次里的每一步都是条目（item）。SQLite 分别保存会话、轮次、条目和模型响应。这一页讲每个概念是什么、怎样诞生、经过哪些状态、怎样结束，以及它们之间的约束。

状态怎样写、视图怎样读、变化怎样通知见 [引擎架构](https://ollupi.app/zh/engine/architecture)。本页按当前代码写，面向贡献者。

```mermaid
flowchart LR
  user["用户"] --> env["执行环境<br/>environments"]
  user --> ws["工作区<br/>workspaces"]
  ws --> thread["会话<br/>threads"]
  env --> thread
  thread --> turn["轮次<br/>turns"]
  turn --> item["条目<br/>items"]
  turn --> response["模型响应<br/>responses"]
  thread -- "子 agent" --> child["子会话<br/>parent_id"]
```

| 概念 | 是什么 | 保存在 | 归属 | 怎样结束 |
|---|---|---|---|---|
| 工作区 | 一个项目、一个中枢或一个环境的临时文件夹，带一层权限设置；GitHub 项目可在多个环境分别检出 | `workspaces`；项目链接在 `workspace_repositories` | 用户；临时与中枢工作区还固定属于一个环境 | 只能归档，不能删除；临时工作区随环境一起删 |
| 会话 | 一段对话，引用一个工作区，并单独记录实际运行的执行环境 | `threads` | 用户；子会话还属于父会话的一个调用 | 归档或删除，二者都要求空闲 |
| 轮次 | 用户（或定时任务、父 agent）交给 agent 的一件事 | `turns` | 会话 | `completed` / `failed` / `interrupted` |
| 条目 | 轮次里的一步：一条消息、一段思考、一次工具调用…… | `items` | 会话和轮次 | `completed` / `failed` / `declined` |

## 工作区

工作区是用户组织会话、指令和权限的单位。执行环境是部署提供的某种沙箱（`sandbox.Provider`）的一个实例，第一次用到时才打开。临时工作区和中枢工作区各自固定在一个环境；GitHub 项目工作区描述的是仓库，可以在不同环境中分别解析成不同的受管检出。每个会话同时引用工作区和启动时选择的环境，工具调用始终在这二者解析出的文件夹里执行；工作区的权限设置是权限分层里的一层（部署 → 用户 → 工作区 → 会话）。

每个执行环境都有一个临时工作区（`kind` 为 `scratch`），随环境一起建、一起删，`root` 为空，文件夹就是环境自己的文件夹。开会话时不指定工作区，会话就进所选环境（默认用户的第一个环境）的临时工作区。临时工作区不能归档（`app.ErrScratchWorkspace`）。

```mermaid
stateDiagram-v2
  state "使用中" as live
  state "已归档" as archived
  [*] --> live: AddWorkspace
  live --> live: 改名 / 改权限
  live --> archived: ArchiveWorkspace(true)
  archived --> live: ArchiveWorkspace(false)<br/>或对同一文件夹再 AddWorkspace
```

- **仓库项目**：`app.AddWorkspace` 的仓库路径要求一个规范的 GitHub HTTPS 或 SSH 仓库链接。只给链接时先登记项目，不立即接触沙箱；也可以同时给环境和现有的独立 Git checkout，把它登记成待导入的原始检出。同一用户的同一仓库只登记一次，重复添加会返回现有项目或恢复归档；已有项目也可用 `app.LinkWorkspaceRepository` 补上链接，但不能换成另一个仓库。
- **受管检出**：`workspace/resolve` 只读工作区和环境元数据。独立 Mac runner 在实际打开环境时记录根目录，记录之前返回空路径。浏览会话历史不会打开沙箱。显式调用 `workspace/statFile` 会在沙箱中探测已有文件。首次在某个环境实际访问项目文件、使用 Git、打开终端或运行 agent 时，`app.checkout` 在环境根目录的 `repositories/<owner>/<repository>` 下准备检出。已有目录必须有 `.git`，且 `remote.origin.url` 必须仍是同一个 GitHub 仓库；否则拒绝复用。没有目录时通过 Provider 的 `CloneRepository` 能力或非交互式 `git clone` 建立临时目录，校验后再原子发布。一个导入的旧检出第一次在原环境使用时会被复制到受管位置，原目录保留；保存成功后，项目不再绑定那个旧路径。每个会话把环境记在 `threads.environment_id`，因此后来切换查看环境不会改变它正在使用的检出。
- **归档**：已归档的工作区不能新建会话，名下的会话也不能发新消息（`account.ErrWorkspaceArchived`）。
- **指令**：`app.UpdateWorkspaceInstructions` 给工作区一段指令（最多两万字）。这个工作区里每个会话、每个角色的系统提示词都带上它，放在角色规则之后（`# WORKSPACE INSTRUCTIONS`）。
- **工具来源**：`app.UpdateWorkspaceProviders` 给工作区开（`enabled`）或关（`disabled`）某些 provider 的工具，名字要是用户工具里有的 provider。部署可以把一些 provider 设成默认关闭（`host.Config.OptIn`）：它们只在 `enabled` 里写了它们的工作区出现，没挂工作区的会话里也没有。这一层排在工作区权限之后（`account.Layers`），对所有角色都生效；`disabled` 优先于 `enabled`。
- **类型**：工作区是项目（`project`）、中枢（`hub`）或临时（`scratch`）。仓库项目由 GitHub 地址标识，可导入已有检出。本地文件夹项目保存 Desktop 本机环境 ID 和目录，可直接使用非 Git 目录，只能在所绑定的环境执行。中枢和临时工作区的文件夹由执行环境保管。中枢由 `app.StartHub` 建：在用户第一个环境替它保管的文件夹里（`Box.Folder("super-agent")`），已有就返回它，归档了就恢复；每个用户只有一个。`server.New` 启用中枢；直接嵌入 `host.New` 时需要打开 `host.Config.Hub` 才注册中枢工具，没有中枢工具时 `StartHub` 被拒绝（`app.ErrNoHub`）；会话不记这个类型，它在哪种工作区里，每一轮就按哪种选角色（见"轮次"）。
- **中枢**：中枢工作区里的会话以 `hub-main-agent` 运行。它不做项目里的活，用中枢专有的工具（`tool/builtin/hub`）把工作交给项目：`list_workspaces` 列出工作区，随后并行调用 `read_workspace_readme` 读取候选项目根目录的当前 README.md（缺失时返回空内容），结合项目职责选择工作区；`start_conversation` 在一个项目工作区里新建会话并发出第一条消息，`send_message` 给一个项目工作区里的会话发消息，分别走 `app.HandOff` 和 `app.Send`，共用 `app.queue`。发送者记在消息上，不写进正文：`app.Input.From` 是发消息的中枢会话，app 核对它是这个用户的会话后，把它的 id 和当时的标题记进用户消息（`conversation.UserMessage.From`、`Item.From`），协议里是这条消息的 `sentByThreadId`，`read_conversation` 里是它的 `from`；给模型看的消息头写成 `[sent <时间> by the hub conversation "<标题>" on the user's behalf]`，摘要后保留的最近一条用户原话也注明发送者。会话按它所在工作区的权限运行，中枢角色自带的规则放行这两个调用和 `set_conversation_model`；`list_conversations` 默认列出中枢工作区里任何一个会话开过的会话（按 `items_calls` 索引从这些会话里的 `start_conversation` 调用找，`Reader.Calls`），也能按 id 或工作区查用户的任何会话，给出状态、排队的轮次、最后一轮怎样结束、是否已读和最后回答的开头；`read_conversation` 给出一个会话最近几轮的消息。中枢不能把工作交给中枢工作区，也不能启动子 agent 或用浏览器；其他角色都没有这些工具。
- **中枢的待办**：中枢的待办和已完成事项存在引擎里，`todos` 表（迁移 0012）是唯一的真相：一条待办有 id、标题、状态（`open` 未开始 / `handed` 已交给会话 / `done` 完成 / `dropped` 放弃）、指向的项目工作区与会话、备注、完成时的一句话结果和结束时间（`ended_at`，归档按它分月）。中枢会话用 `add_todo` / `update_todo` / `list_todos` 维护它们；交给项目时用 `start_conversation` 的 `todo` 参数：`app.HandOff` 在一个事务里新建会话、发出第一条消息、链接待办并置 `handed`，任何一步被拒绝，三样都不留下。待办跟着用户走，不跟着文件夹：中枢换了工作区，待办还在。删掉一个会话时，挂在它上面的 `handed` 待办退回 `open` 并解除链接。桌面端用 `todo/list` 读、`todo/update` 改，每次 Add/Put 成功都收到 `todo/changed`。

代码：[account/account.go](../account/account.go)、[app/owned.go](../app/owned.go)、[app/checkouts.go](../app/checkouts.go)、[app/places.go](../app/places.go)、[tool/builtin/hub/](../tool/builtin/hub/)、[store/sqlite/owned.go](../store/sqlite/owned.go)。

## 会话

### 首条消息和断线恢复

`thread/start` 可以只创建空会话。Desktop 先分配标准小写 UUID v4 给 `firstMessage.threadId`，再通过 `app.StartWithMessage` 在同一写事务里创建会话、应用可选的 `approvalPolicy`、排入第一轮。没有首条消息时不能单传审批策略。已有同一用户的会话时重复 UUID 返回原会话，换内容须换 UUID。

后续 `turn/start` 和 `turn/steer` 可用非空的 `clientRequestId`（最多 128 字节）去重。前者定位轮次，后者定位插话条目，并核对 `expectedTurnId`。重连后用 `thread/resume` 读取结果。提交去重只覆盖同一会话中的同一意图，不能保证外部系统的副作用恰好执行一次。

新轮次在接受消息的事务内分配 ID，并一起写入 `TurnQueued` 和 `UserMessage`。调度器只推进已入队的轮次。

`turn/steer` 返回实际接收消息的 `turnId`。插话和正常结束按写事务的提交顺序处理。

- 插话先提交时，正常结束事务会重新运行 `agent.Next`。如果新消息尚未得到回答，Runner 继续推进原轮次。
- 正常结束先提交时，插话按普通发送规则进入队尾，保留已排队的任务，并使用新轮次的模型选择规则。归档、队列满等限制仍然生效。
- 已中断或失败的目标不会自动重开。用同一请求键和原来的 `expectedTurnId` 重试已接受的消息，会返回首次提交的轮次。重试时不要把 `expectedTurnId` 换成新轮次 ID。

### 归属和约束

会话是一段对话。它引用一个工作区和一个执行环境，并带一层自己的权限设置。临时、中枢和没有仓库链接的旧项目只能使用工作区自己的环境；GitHub 项目可以在创建会话时选择用户的任一环境，省略时使用项目保存的环境或用户的第一个环境。这个选择写进 `threads.environment_id`，之后每一轮、同一工作区的 `workspaceFile` 输入、设备调用、文件操作和终端都沿用它；经 `POST /uploads` 上传的设备本地附件不从这个环境按路径读取。

- **顶层会话**：用户通过 `app.StartThread` 创建，出现在会话列表里。
- **子会话**：子 agent 的会话。父会话里启动它的调用结束时，runner 在同一事务里创建子会话、给它排上第一个轮次和任务消息（`run.launch`）。它记着 `parent_id`、`parent_item` 和它的角色（`role`，即启动它的工具；顶层会话的角色每一轮现选，这一列为空），继承父会话的工作区和权限设置（启动时把父会话的会话级权限复制一份，之后两个会话各改各的，已批准过的"总是允许"仍按所在工作区共享）。用户可以像对顶层会话一样给它发消息、插话、中断，这些轮次沿用它的角色。
- **委派与汇报**　`general-sub-agent` 负责实施和调查。调查时根据代码、文档和网页给出结论与出处。仅调查时，任务要求它保持现状，角色本身仍有执行权限。`verify-sub-agent` 独立验收已完成的工作，可以构建、测试和检查实际行为，只读、无 Web 权限，不做修复。子会话只向启动它的父轮次汇报。默认等待、并行委派和后台执行见[计划与分工](plan.md)。子会话不出现在会话列表和搜索里，随父会话一起删除。
- **角色与技能**　主 agent 和 General 共用写代码、写作、画图和操作浏览器的规则。每个技能按自身设置分配给角色。升级时，旧调查角色的技能授权并入 General，重复授权只保留一份。旧调查会话在客户端显示为 General，恢复执行时仍受原权限限制。

```mermaid
stateDiagram-v2
  state "使用中" as live
  state "已归档" as archived
  [*] --> live: StartThread / 子 agent 启动
  live --> live: 发消息 / 改名 / 改权限 / 标记已读
  live --> archived: ArchiveThread(true)<br/>要求空闲
  archived --> live: ArchiveThread(false)
  live --> [*]: DeleteThread<br/>要求空闲
  archived --> [*]: DeleteThread
```

- **当前轮次**：按轮次顺序第一个还没结束的轮次（`View.Active`）。其余没结束的排在它后面（`View.Behind`）。同一会话任何时刻只运行当前轮次。
- **会话状态**从视图算出（`View.Status`）：没有当前轮次是 `idle`；当前轮次在等审批或回答是 `waitingOnApproval` / `waitingOnUserInput`；否则是 `active`。
- **可运行**：有当前轮次且它不在等任何东西（`View.Runnable`）。store 记下它变成可运行的时刻，调度器按这个时刻先后取会话。
- **未读**：顶层会话的轮次结束时写 `replied_at`；标记已读时写 `read_at`。
- **归档、删除**都要求会话空闲。已归档的会话不能发新消息（`app.ErrThreadArchived`）。删除父会话时还会在同一事务中检查所有子会话。即使父会话已经空闲，只要子会话仍在处理后续消息，就返回 `app.ErrThreadBusy`。删除成功时，轮次、条目、响应、子会话、它们的定时任务和附件一起删掉。

代码：[app/threads.go](../app/threads.go)、[store/sqlite/conversations.go](../store/sqlite/conversations.go)。

- **看别的会话**：`tool/builtin/conversations`（provider `conversations`）给主 agent 和中枢两样只读工具，任何部署都有，不随中枢开关：`find_conversations` 按工作区列出会话，工作区可以用 id、名字或文件夹名指定，给出会话 id、状态、排队的轮次、最后一轮怎样结束和最后回答的开头；`read_conversation_trace` 给出一个会话最近几轮里的每一项——用户消息、agent 回答、每次工具调用及其参数、结束状态和错误、跑挂的模型调用、通知和子 agent 报告，默认只取最后一轮的最后 20 项（`turns`、`items` 可调，每段文字截到 400–600 字）。两者还给出 `context`：这个会话最后一次模型调用把窗口花在哪——`budgetTokens`、`systemTokens`、`messagesTokens`、`toolsTokens`、`estimatedTokens`，把“工具定义太长”和“历史太长”分开看。它读的是引擎自己的存储，所以命令被 runner 挡住 `data` 目录时它照样能看；通用、探索、验收子 agent 都没有这两样工具。

## 轮次

轮次是交给 agent 的一件事。它有三个来源，都是追加 `TurnQueued` 和一条 `UserMessage`：

| 来源 | 写入 |
|---|---|
| 用户发消息 | `app.Send`，每条消息一个轮次 |
| 定时任务到点 | `cron.Run` 调 `app.Scheduled`，`TurnQueued.CronJob` 记着任务 |
| 子 agent 被启动 | `run.launch`，和父会话里结束启动调用的记录在同一个事务里 |

中枢用 `list_models` 查看可用连接，可在 `start_conversation` 或 `send_message` 指定 `connection`，也可用 `set_conversation_model` 单独设置一个会话的 `nextConnection`。入队时依次采用显式选择、会话的待用连接、最近入队的模型、用户默认值。入队成功后，清除待用连接并沿用新一轮的模型。已入队的轮次保留原来的 `TurnQueued.Model`。

`TurnQueued.Role` 记录本轮角色。子会话沿用自己的角色，中枢使用 `hub-main-agent`，普通新会话统一使用 `full-main-agent`。旧的 `compact-main-agent` 标识可以继续读取，与主角色使用相同的规则和核心工具。

会话空闲时，新轮次就是当前轮次；会话忙时它排在后面，等前面的轮次结束。排队上限是 20 个轮次（`maxQueued`）。用户想把话说给正在运行的轮次，用 `app.Steer`：消息追加进当前轮次，agent 在下一步读到它。

### 父子任务分工

普通主角色 Full 和 Compact 共用[委派规则](../agent/rules.go)。优先使用现有材料，少量独立读取可以同批执行。需要隔离大量上下文、生产独立成果或复核已完成工作时，在现有 `prompt` 字段内写清子方交付物、用途、主方保留工作、排除项、结束条件和缺证时的报告方式。

[本轮计划](../run/delegation.go) 在模型准入后从当前轮次的 WorkingView 读取成功派发的记录和最近一次成功的内置 `update_plan`。主方可直接用 `description` 和 `prompt` 委派，子会话和报告按启动调用 ID 关联。需要绑定计划时，先在计划中声明步骤的 `id` 和 `owner`，然后用相同的 `step_id` 调用相应角色。两次调用可在同一回复内依序发出。用户插话后，已有委派仍保留，新派发要绑定步骤时须先更新计划。

单个刚启动的任务直接使用启动结果里的交接说明。之后仍有未回报任务时，普通工具决策会看到主方的进行中步骤（如有）、未回报总数、最多四个步骤编号、角色与标题，以及已回报数量。步骤和标题作为不可信数据，与运行时指令分开发送。回报数量包含失败回执，不代表验收通过。若所有子任务都已回报，且本轮最新动作是报告后的首次成功计划更新，对应步骤仍为待处理时会提示主方检查证据和缺口。用户插话后不追溯此前的回报。

提示占用本次上下文，沿用 Tail 处理，不新增会话条目，也不进入压缩摘要。历史启动记录仍可还原当前分工。后台工具、子角色、强制无工具收尾和输出恢复不走这个提示分支。[提交校验](../run/plan.go)在创建子会话前检查在途重复派发。传入步骤编号时还会核对计划和角色。更新计划时保留未回报的步骤，收到成功报告后主方才能标记该委派步骤完成。

### 编程任务的验收

主代理和通用子代理按[工作规则](../agent/rules.go)从用户要求中确定调用方式和预期结果。验证时要核对命令退出状态、断言和实际产物。命令执行成功只说明这条命令正常退出。输入和相关条件未变时，已有的通过结果可以复用。修复具体问题后，重跑受影响的检查。要求已验证、必要报告已到齐时就交付，无法验证的部分说明原因。

[运行时](../run/model.go)保留工具结果、委派状态、截断恢复和停止使用工具的指令。它不根据模型调用次数、计划步骤、文件数量、函数签名或命令退出状态额外插入验收提示，也不强制启动验证代理。

### 状态

轮次没有状态列。它要么已结束（`TurnEnded` 记着 `completed` / `failed` / `interrupted` 和原因），要么没结束；没结束的轮次是当前轮次，或排在后面。当前轮次在做什么，看它的条目：

| 看到的 | 意思 | 调度器 |
|---|---|---|
| 不在等任何东西 | 可运行 | 有空槽位就运行它 |
| 有调用在等审批 / 等回答 | 等用户 | 不运行；用户决定或回答后又可运行 |
| 同一回复的工具已全部执行，仍有默认等待的调用未汇报 | 等报告（`WaitReports`） | 等这些报告全部到齐，用户插话可提前唤醒 |
| 已经回答，还有后台调用未汇报 | 等报告（`WaitReports`） | 收到任一报告或用户插话时恢复 |

```mermaid
stateDiagram-v2
  [*] --> queued: TurnQueued
  queued --> current: 前面的轮次结束
  current --> waiting: 调用要审批 / 提问<br/>或等待工具报告
  waiting --> current: 决定 / 回答 / 报告 / 插话
  current --> ended: TurnEnded
  waiting --> ended: 中断
  queued --> ended: 中断（随父轮次停止）
  ended --> [*]
  state ended {
    completed
    failed
    interrupted
  }
```

谁让轮次前进：

- **会话调度**使用 `schedule.Agents`。主会话优先，恢复时同类会话按可运行时间排序，之后新会话按提交通知顺序入队。`Slots` 默认 32，`UserSlots` 默认等于 `Slots`。一次运行的 `RunLimit` 默认四小时，从接管会话开始计时，包含模型和前台工具的排队与执行时间。留在 SQLite 等待接管的时间不计入本次运行期限。等待审批、用户输入、设备或后台报告时结束本次运行。
- **工具调度**使用 `schedule.Tools`。前后台工具共用 `TaskSlots`（默认 100）和 `UserTaskSlots`（默认 100）。每个前台调用占一个工具槽位，跟随原轮次的运行期限。后台任务恢复时按创建时间排序，之后按提交通知顺序入队，获准执行后单独计算 `TaskLimit`（默认一小时）。前台批次成功交给工具调度器后释放 Agent 槽位。工具提交 channel 满时，提交者持有槽位等待。
- **插话与工具启动**按 SQLite 写入顺序处理。前台工具和设备调用在提交 `ToolStarted` 前复查同轮新消息。后台任务在创建和登记实际开始时分别复查。若插话先提交，尚未启动的旧调用会被跳过。已启动的调用可能已产生副作用，插话不会撤销这些操作。
- **运行**由 `Execution.Advance` 读取执行视图，交给 `agent.Next` 决定下一步。
  - `CallModel` 根据需要追加记忆（`Recalled`），再由 `prompt.Window.Next` 准备下一次请求。普通回复的流式文字作为增量发到 feed，不落库。回复、消息和经过权限判定的工具调用在一次提交里写下。
    - **记忆**在新输入或压缩后按最近一次用户请求重新筛选。结果相同时复用已保存的记忆。用户关闭记忆或角色不启用记忆时，普通请求跳过历史召回内容。
    - **推理设置**由 [OpenAI 兼容客户端](../pkg/llm/openai.go)转发。运行时显式指定的 `reasoning_effort` 优先。未指定或选用 `default` 时，只有模型目录明确设置了思考开关，才发送 `enable_thinking`。两者均未设置时沿用服务端默认值。推理和可见输出共用 `max_tokens`，单独的推理上限由 Splash 等服务端管理。
    - **输出恢复**沿用原推理设置。[恢复逻辑](../run/recovery.go)保留可见文字，丢弃截断的工具调用批次。连续两次截断或空回复都没有可续写的文字时停止重试。剩余时间和重试次数只用于内部检查。
    - **工具防重放**从最近一次工具批次截断开始。只截断推理或正文、正常停止却未返回内容，都不会单独开启防重放。恢复时先读取文件或调用被拒绝，仍会检查重复操作。新的一次非只读工具调用完成并提交结果后，后续回复可以重新请求原来的检查命令。运行时不会自动重跑命令，新的调用仍按现有权限规则处理。
    - **文件重读**每次都执行并保存原始结果。同一轮内，在最近一条用户消息或后台报告之后，若 `read_file` 再次读到同一路径、同版本、完全相同的完整文本，且此前的全文在当前请求里仍可见，[工具反馈](../prompt/observation.go)在本次返回时给模型发送路径、版本和指向首次调用 ID 的 `same_result_as`。正文不足 320 字节或引用不能节省空间时保留原文。分页、长行缩略和截断结果保持原样。按文件行续读用 `read_file` 的 `nextOffset` 作为下次 `offset`，补读已保存输出中省略的字符用 `read_tool_output` 的 `output_id` 和 `offset`。
    - **预算**按预留输出后的输入窗口计算。普通请求和摘要各自使用同一连接、同一模型的历史用量校准。普通候选的校准值达到输入预算的 60% 时，对已识别的 Splash 模型调用 `/v1/chat/completions/count_tokens`，按正式请求的脱敏内容、工具声明和推理设置计数。计数不生成回答，单次超时 2 秒，不重试。连接不支持或计数失败时沿用估算。
    - **压缩判断**在输入超过预算的 80% 时触发。先尝试将旧工具结果和后台报告缩短到每条约 512 个估算 token，保留最近一次交互。常规候选已经计数时，缩短后内容有变化就重新计数，即使常规候选实测超过输入上限也先尝试缩短。缩短后回到 80% 以内就直接采用。否则沿用原有摘要判断，常规请求需有至少占输入预算 10% 的可替换历史，超过硬上限时有可替换历史就压缩。仅靠估算判定超过硬上限时仍直接进入原有超限处理。
    - **保留范围**按实际渲染的内容计算。优先保留最近的完整轮次，目标为输入窗口的 20%。长轮次可以在两次回复之间切开，每次回复和它的所有工具结果一起保留或一起压缩。最新交互和本轮尚未读到的附件留给主模型。若缩短旧摘要和工具结果后仍超限，发送前会报出所需 token 和输入上限。
    - **摘要**使用独立的短系统提示，不带工具定义和历史推理文本。每次从最早尚未覆盖的内容连续读取，预算为输入窗口的 40%。支持计数的连接会单独核对完整摘要请求。超出目标时缩小打包预算，重新选择覆盖范围并复核。单次交互过大时才摘录，必要时也会摘录过长的旧摘要，并标明省略位置。原始会话记录保持完整。`Compacted.ThroughSeq` 记下本次实际覆盖的最后一项。下一步从最新会话视图继续，压缩期间追加的消息也会保留。
  - `RunTools` 把连续且允许并行的只读调用分成每组最多 8 个，其余一次一个。前台调用在内存排队时保留 `pending`，取得工具槽位才提交 `ToolStarted`。整组返回后按模型给出的顺序提交结果，再推进会话。工具的结果也可以是一个问题（`InputAsked`）或要启动的子 agent。工具声明 `Background`（`never` / `optional` / `always`）；`run_command` 是 `optional`，模型传 `background: true` 时这次调用就成为后台调用。后台调用从不和只读调用并行成组；一个事务里追加 `ToolStarted`、`TaskLaunched` 和启动回执 `ToolResult`，在发起调用的 Item 上登记排队时间和调用者上下文，轮次可以继续（`run.launchTask`）。实际执行前，`StartTask` 只允许首次登记 `task_started_at`。后台结果作为 `TaskReported` 写回原轮次，同一事务清除该 Item 的排队信息（`run.ReportTask`）。
  - 子代理工具默认等待。启动回执 `ToolResult.WaitForReport` 决定下一次模型调用是否等报告，旧回执没有此标记。工具执行与创建子会话的方式不变。当前回复中所有工具处理完后，调度器才暂停父会话，释放执行槽位。传入 `background: true` 时，父会话可以继续执行独立工作。用户插话会解除此前调用的即时等待，原调用仍需在轮次结束前汇报。
  - `SkipTools`：用户拒绝了某个调用、或预算用完后，剩下的调用不执行，记为跳过。
  - **工具清单按需提供**。`prompt.Window.Offer` 按当前权限、设备和任务筛选，先给角色核心工具与 `load_tools`，只把延迟目录的前 64 个名称写进提示。其余仍可通过检索发现。加载成功后，定义随下一次请求发送。新任务重新选择，运行时仍逐次检查授权。没有加载器或核心清单时提供全部可用工具。详见[工具设计](https://ollupi.app/zh/engine/tools)。
  - **配套说明**：浏览器工具可调用时加入浏览器操作说明。
  - **技能目录**只列当前用户和角色可见的技能。[目录生成逻辑](../prompt/system.go)优先使用技能作者编写的 `short_description`，缺失时使用完整 `description`。预算为输入窗口的 4%，最低 256 tokens。超出预算时先省去回退的长描述，再退回名称索引。名称也放不下时注明省略数量。目录不会截断单条描述。若 `list_skills` 可直接调用或按需加载，目录会提示可查询详情。也可以直接激活已知技能。
  - **查找技能**时，`list_skills` 在名称、短描述和完整描述中按 `query` 匹配子串，忽略大小写。结果按名称排序，只含名称和完整描述。默认每页最多 20 条，`limit` 可指定 1 到 50 条。描述较长时会提前分页。保留同一个查询，把返回的 `next_offset` 传入下一次的 `offset`，直到没有 `next_offset`。管理端的 `skill/list` 仍返回完整清单。
  - **使用技能**时，`activate_skill` 加载正文，返回资源路径和大小，并将文件放到沙箱。后续的 `read_skill_resource` 按路径和字符范围读取文本，要求技能正文仍在当前会话的上下文中。二进制资源由脚本或工具从沙箱读取，模型上下文中只列出路径和大小。若正文因预算不足被省略，先重新激活该技能。
  - `Finish`：轮次已经回答，追加 `TurnEnded{completed}`；父轮次在等的子会话，它被启动的那一轮还在同一事务里把回答作为报告写进父轮次（`ChildReported`）。
  - `Wait`：让出槽位。
- **结束**：`run.End` 结束一个轮次：先关掉它还没结束的调用（等回答的记为跳过，其余记为被拒绝），再停掉它在等、还没汇报的子 agent（不等的照常运行），把还没汇报的后台调用记为随轮次停止并汇报（调度器随之取消它们的运行），最后追加 `TurnEnded`。子会话被启动的那一轮结束时，如果父轮次在等它，就向父轮次汇报；之后的轮次不汇报。
- **中断**：`app.Interrupt` 就是 `run.End(interrupted)`。调度器在 feed 上看到正在运行的会话的轮次结束了，取消对应的运行。
- **失败**：运行出错或超过时限（默认四小时），调度器在让出槽位之前用 `run.End(failed)` 结束轮次。
- **重启恢复**：没有单独的恢复流程。runner 接手一个会话时，先把上一次运行留下的、已开始未结束的调用（`ToolStarted` 之后没有结果）记为被切断：它可能已经生效，agent 被提示先核实再重试，绝不会自动执行两次。后台调用也一样：调度器再取到一个上一个进程已经开始的后台调用（发起调用的 Item 有 `task_started_at`），不再执行，直接汇报它被切断（`run/tools.go` 的 `strandedTask`）。

定时任务的轮次和用户的轮次一样排队。上一次运行还排在别的轮次后面时，这一次跳过且不计数（`cron.send`）。

代码：[agent/agent.go](../agent/agent.go)、[run/](../run/)、[schedule/schedule.go](../schedule/schedule.go)、[app/turns.go](../app/turns.go)、[cron/cron.go](../cron/cron.go)。

## 记忆如何进入下一次请求

每条新用户消息和每次压缩后，`run/model.go` 都会重新匹配记忆。召回期间如果用户在本轮插话，引擎会丢弃尚未写入的旧结果，按最新输入重新匹配。用户只说“继续”时沿用最近一次具体请求。旧快照保留在会话记录里供查看，未命中时不会沿用上一次的快照。模型输入预算的 2% 用于记忆，下限 256、上限 3,200 个估算 token。

- 全局记忆可跨项目查找。要进入常驻画像，还需由复核模型判定为无条件的沟通或协作偏好，并有至少两条不同的用户消息支持。
- 任务相关记忆先按关键词匹配，缺少关键词时按适用条件匹配，两者都没有时按主题匹配。仅在正文不超过 256 个字符或用户编辑过时，才同时匹配正文。同主题同时命中时优先使用工作区记忆。例如，Web 前端语言偏好可以跨项目检索，处理 SwiftUI 导航时无需带入。
- 其他可复用的工作区流程、决策等最多展示六个标题。`memory_search` 可通过 ID 或关键词查全文。只有该工具返回的记忆计入使用次数。自动展示和设置页查找不会改变排名。

### 空闲时整理

`extract.Extractor` 按用户读取已结束的轮次，跳过子会话和定时任务。每次处理一个轮次中的一段，先提取候选，再让模型对照原始证据和相关旧记忆复核。没有候选就跳过复核。模型可以合并、更新或撤下记忆。偏好必须引用用户原话。用户编辑的内容受保护，已遗忘的来源从证据中过滤。

`memory_state` 中的游标表示已入队的位置，未完成的任务另存轮次引用、分段进度和重试信息。每段结果与队列进度在同一事务中提交。失败的任务独立退避，较旧的轮次不能覆盖已有更新证据的记忆。使用同一模型连接时，前台请求会取消后台调用，空闲两秒后可重新尝试，不计失败。

升级时，迁移 37 会撤下仅由工具调用支持且未经用户编辑的自动偏好，保留记录和来源。首次在开启记忆与学习的情况下运行时，后台按旧记忆实际引用的证据复查存量记录。这次按来源复查只执行一次。

从 v0.35.46 起，存量记忆还有独立的整理队列。开启记忆和学习并选好模型后，后台首次空闲时按范围比较现有条目，以后每隔 24 小时检查变化。只有新增或更新过的条目会触发下一轮模型比较。每批最多 16 条，优先放入相关内容。整理会使用学习模型的 token。模型只返回应撤下的条目和应保留的替代条目，服务端校验同一范围、证据先后、手动编辑保护以及并发变化。撤下会保留原文和来源，用户可通过编辑恢复。

网关 `memory/review` 请求全量复查，重复请求合并。进度保存在 `memory_state`，重启后继续。`memory/status` 的 `pendingReviews` 表示待处理批次（计划生成前为 1），`reviewRetired` 表示最近一次整理实际撤下的数量。没有任务或撤下数为零时相应字段省略。

## 条目

条目是轮次里的一步，由一个或多个事件更新：一次工具调用从 `ToolCall` 开始，依次可能有 `ApprovalAsked`、`Decided`、`ToolStarted`、`InputAsked`、`Answered`、`ChildLaunched` 或 `TaskLaunched`，到 `ToolResult` 结束。

### 类型

| 类型 | 由哪条记录开始 | 含义 |
|---|---|---|
| `userMessage` | `UserMessage` | 用户消息：开启轮次的消息、插话、子 agent 的任务 |
| `agentMessage` | `AgentMessage` | 模型回答的正文 |
| `reasoning` | `Reasoning` | 模型的思考内容 |
| `toolCall` | `ToolCall` | 一次工具调用，参数、计划、审批、提问、结果都折叠在这一个条目里 |
| `contextCompaction` | `Compacted` | 一次上下文压缩，`text` 是摘要 |
| `memoryContext` | `Recalled` | 这一轮召回的记忆 |
| `notice` | `Notice` | 运行时告诉模型的话，比如工具为什么停了 |
| `error` | `ModelFailed` | 模型调用失败 |
| `agentReport` | `ChildReported` / `TaskReported` | 一个子 agent 或一个后台调用的报告，送回启动它的轮次；后台调用的报告带 `taskId` |

### 状态

| 状态 | 含义 |
|---|---|
| `pending` | 调用已记下、未执行，或在等审批 |
| `inProgress` | 调用已开始执行，或在等用户回答 |
| `completed` | 成功 |
| `failed` | 失败，`error` 写原因 |
| `declined` | 用户拒绝了这次调用、跳过了提问，或轮次结束时它还没执行 |

消息、思考、报告等写下时就已结束；报告带着结果是 `completed`，带着错误（比如随轮次停止、被切断、超过时限）是 `failed`。后台调用的调用条目在开始时就是 `completed`，它的 `ToolResult` 只说明已开始；真正的结果是之后单独的一条报告，可能失败。工具调用：

```mermaid
stateDiagram-v2
  [*] --> pending: ToolCall
  pending --> pending: ApprovalAsked
  pending --> inProgress: ToolStarted<br/>可运行 / 审批通过
  pending --> declined: Decided(decline) / 插话 / 轮次结束
  pending --> failed: 判定拒绝 / 跳过
  inProgress --> inProgress: InputAsked<br/>等用户
  inProgress --> completed: ToolResult / Answered
  inProgress --> failed: ToolResult 带错误 / 重启时被切断
  inProgress --> declined: 跳过提问 / 轮次结束
  completed --> [*]
  failed --> [*]
  declined --> [*]
```

### 写入约束

`conversation.Check` 是唯一的守门人：

- 已结束的轮次不能再追加任何记录；还有调用没结束时不能追加 `TurnEnded`。
- 排在后面的轮次只能追加用户消息和 `TurnEnded`；其余记录只能写给当前轮次。
- 新条目要用新的 id；调用的每一步都要接在它当前的状态之后（比如只有在等审批的调用才能 `Decided`，只有在等回答的调用才能 `Answered`）。
- 记录写下后不再修改；审批依据的参数和计划（`Prepared`）就是 `ToolCall` 记下的那份，不会被悄悄换掉。

代码：[conversation/check.go](../conversation/check.go)、[conversation/view.go](../conversation/view.go)。

## 四者之间的约束

| 操作 | 要求 | 对下层的影响 |
|---|---|---|
| 归档工作区 | 无 | 不能新建会话，名下会话不能发新消息 |
| 归档会话 | 空闲 | 不能发新消息 |
| 删除会话 | 空闲 | 轮次、条目、响应、子会话、定时任务、附件一起删除 |
| 结束轮次 | 有当前轮次 | 还没结束的调用先关掉；它在等的子 agent 被停掉并汇报，不等的照常运行；还没汇报的后台调用记为随轮次停止并被取消；子会话被启动的那一轮向在等它的父轮次汇报；排在后面的轮次成为当前轮次 |
| 追加记录 | 通过 `conversation.Check` | 可能让会话变得可运行，调度器从 feed 得知 |
