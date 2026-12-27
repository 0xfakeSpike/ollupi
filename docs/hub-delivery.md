# Super Agent 如何跟进跨项目交付

设计评审稿 · 引擎 `483a51a` · Desktop `2ed240b` · iOS `55b091d`。下文的表、协议和开关均为提案。文中的时限和次数是首轮实验值。

**目标是让用户交代一次，只在需要决策和收到最终交付时回来。** 一次 Hub 请求可以派给多个独立项目。服务端记住每次派发对应的轮次，核对实际产物，最后在 Super Agent 中更新一张汇总卡。用户随时可以打开项目查看过程或接管。

例如用户说「核对 Desktop 和 iOS 两份安装说明，给出各自支持的版本和出处，列出差异。只读，不改文件」。预期体验如下。

| 时刻 | 系统做什么 | 用户看到什么 |
|---|---|---|
| 派给两个项目 | 保存两份分工和同一条原始要求 | Hub 卡片显示 0/2，原项目会话可打开 |
| Desktop 返回版本和出处 | 核对引用和文件内容 | 卡片更新到 1/2，系统不弹窗 |
| iOS 只说「已检查」 | 缺出处，满足只读补查条件时在原会话补一次 | 原卡显示补查中，依旧是两项 |
| 补查需要审批 | 原项目保留审批权，直接使用现有请求 | 点一次提醒就能打开对应审批 |
| 两份证据齐全 | 核对跨项目差异，写入汇总及出处 | 一条交付提醒，打开就能读结论 |

首期覆盖 Hub 的 `start_conversation` 和 `send_message` 发往普通项目主会话的新派发，包括没有 Todo 的派发。普通直聊、项目内子 Agent、Radar、定时任务自身的轮次沿用原行为。历史数据不追溯自动验收。Hub 调用只切换模型时不建立派发。

## 一、三个 P0 共用同一份派发记录

| 已有实现 | 设计选择 |
|---|---|
| [Hub 工具](../tool/builtin/hub/hub.go)返回项目 thread 和 turn。[HandOff](../app/threads.go)在事务中创建会话、入队、关联待办，[Send](../app/turns.go)给已有会话排队 | 两条路径都在入队事务里写派发。会话可以反复使用，每次只认指定轮次 |
| [子会话结束](../run/end.go)向父调用回报，父轮结束还会中断未完子任务 | Hub 派发保持独立根会话。Hub 当轮答完即释放资源，跨日项目可继续运行 |
| [计划校验](../run/plan.go)约束同轮 step 和 owner。[Todo](../account/account.go)跨轮保存 open、handed、done、dropped | 保留两种对象。验收状态单独记录，兼容旧端。手工勾选只表示用户处理过 |
| [存储投影](../store/sqlite/conversations.go)为终态写入 turns.ended_seq。[Profile.Completed](../products/roles.go)只处理正常结束，目前交给 Radar | 按派发关联已结束轮次。即使失败、停止、掉线或错过 Feed，也能按持久状态恢复 |
| [依赖边界测试](../products/boundary_test.go)禁止运行时反向引用产品包 | 协调逻辑在 products/hub，事务入口在 app，host 注入能力。run、agent、schedule 无需识别 Hub 业务 |

### 两张表，三个独立的事实

一张 `hub_briefs` 对应一个发起派发的 Hub 轮次，也承担汇总和跨端投递。一条 `hub_dispatches` 对应一个项目执行轮次，兼作待处理回报。执行结果仍以 `turns` 为准。无需复制完整消息、工具日志或建立通用消息总线。

下面是拟议迁移的核心 SQL。以当前 0048 为基线，时间字段统一用 UTC Unix 毫秒。UID 由服务端生成。所有对外查询按连接身份限定 user_id，新增记录还需在同一事务里检查两端线程归属和工作区类型。

```sql
CREATE TABLE hub_briefs (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  hub_thread TEXT NOT NULL,
  hub_turn TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT 'open'
    CHECK (state IN ('open','ready','needs_user','closed','cancelled')),
  level INTEGER NOT NULL DEFAULT 0 CHECK (level BETWEEN 0 AND 2),
  card TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(card)),
  alert_rev INTEGER NOT NULL DEFAULT 0,
  seen_rev INTEGER NOT NULL DEFAULT 0,
  claimed_rev INTEGER NOT NULL DEFAULT 0,
  updated_ms INTEGER NOT NULL,
  UNIQUE(user_id,hub_thread,hub_turn),
  FOREIGN KEY(hub_thread,hub_turn) REFERENCES turns(thread_id,id) ON DELETE CASCADE
);
CREATE INDEX hub_briefs_user ON hub_briefs(user_id,updated_ms DESC,id);

CREATE TABLE hub_dispatches (
  id TEXT PRIMARY KEY,
  brief_id TEXT NOT NULL REFERENCES hub_briefs(id) ON DELETE CASCADE,
  action_key TEXT NOT NULL,
  root_id TEXT NOT NULL,
  attempt INTEGER NOT NULL CHECK (attempt IN (0,1)),
  project_thread TEXT NOT NULL,
  project_turn TEXT NOT NULL,
  todo_id INTEGER,
  contract TEXT NOT NULL CHECK (json_valid(contract)),
  phase TEXT NOT NULL DEFAULT 'running'
    CHECK (phase IN ('running','pending','checking','reworked','accepted',
                     'needs_user','stopped','stale')),
  evidence TEXT CHECK (json_valid(evidence)),
  due_ms INTEGER NOT NULL DEFAULT 0,
  generation INTEGER NOT NULL DEFAULT 0,
  tries INTEGER NOT NULL DEFAULT 0,
  UNIQUE(brief_id,action_key),
  UNIQUE(root_id,attempt),
  UNIQUE(project_thread,project_turn),
  FOREIGN KEY(project_thread,project_turn) REFERENCES turns(thread_id,id) ON DELETE CASCADE
);
CREATE INDEX hub_dispatch_due ON hub_dispatches(phase,due_ms,id);
```

- `action_key` 首派为 `call/<Hub 工具 Item ID>`，补查为 `repair/<root_id>/1`。首次 root_id 等于自身 id。汇总仅取每个 root 的最新 attempt。两次不同调用即使文字相同也不靠字符串去重。
- `contract` 保存派发 item、原始用户消息 ID 和序号、目标 workspace、验收条件、允许补查的边界、Todo 版本及项目首条消息 ID。原话从源条目取，按目标最小化提供，跨项目不复制整段私有对话。来源缺失时不能声称已验收。
- `evidence` 保存逐项判断、引用 ID、文件摘要、检查时间、缺口和模型调用 ID。卡片只存结论及可授权下钻的引用。删除项目线程时先在删除事务中撤销相关批次、清除卡片敏感内容和残余引用，再级联删除目标派发，向客户端发撤销。删除 Hub 清除所属卡片和派发，不删除项目。归档或切换当前 Hub 后冻结旧批次，禁止把旧结果悄悄送进新 Hub。

## 二、P0-A　项目交卷后自动回到 Super Agent

### 1. 在派发提交时建立关联

[ToolBatch.Invoke](../run/tools.go) 已将工具项 ID 写入 `c.Item`。由 Hub provider 传给 App 的内部参数，模型和外部 RPC 都不能指定。新建项目走 `HandOff`，已有项目给 `sendAttached` 增加内部参数或抽出共享的 `queueHubDispatch(tx,...)`。普通用户的 `Send` 不变。不要只凭 `From` 推断来源，Radar 等路径也可能有发送方。

```text
Store.Update
  查来源 Hub、ItemTurn 和 LookupItem，验证角色、工具、身份及参数
  按来源轮次 + action_key 查重，命中时返回原 thread、turn
  校验首次调用仍有效，目标为同用户的项目根会话
  获取或建立本轮 brief，复用原入队与可选 Todo 绑定
  写入 dispatch，更新 brief 并发布用户级变更
提交后才返回 Started
```

派发工具执行和父工具结果写回是两个事务。若前者提交后进程崩溃，重启靠派发表找回项目，在 Hub 查询结果中显示「已派发，原调用回执中断」。对同一个仍在处理的 Todo 再次开新会话，先返回已有分工或要求明确改派。保留原有未知副作用保护，不能重放任意已开始的工具。

### 2. 回收终态，按批次验收

在 [Host.Run](../host/host.go) 通过 errgroup 注册 `hub.Coordinator.Run(ctx)`。仅在启用 Hub 跟进的宿主启动。参考 [usage.Recorder](../usage/usage.go) 的订阅和补扫。先订阅，再扫描，回调只写有界提示和非阻塞唤醒，禁止在回调内访问模型、沙箱或执行 Store.Update。

依赖方向沿用 [Hub 当前会话绑定](../products/hub/threads.go) 的做法。产品接口使用 account 中的值类型，SQLite 实现查询，host 注入回调，防止 app 与 products 相互引用。建议的最小接口如下，类型名为设计占位。

```go
// products/hub，Coordinator 只负责调度，DB 写入由 App 封装。
type Backend interface {
    Collect(ctx context.Context, hint Hint, limit int) (more bool, err error)
    Claim(ctx context.Context, now time.Time) (batch *Batch, next time.Time, err error)
    Settle(ctx context.Context, batch Batch, result Review) error
}
type Reviewer interface {
    Review(ctx context.Context, batch Batch) (Review, error)
}
```

`app` 实现 Backend，Collect 用短事务将 running 转 pending，Claim 只锁定到期的最新尝试，Settle 执行条件更新和必要的补查入队。Review 的输入是事务内读取的有界快照，模型和文件读取在事务外完成。若用户在 Hub 原轮已结束后点「停止跟进」，调用下文的 cancel，不能再中断已结束轮次。

正常按变动的 thread 和 turn 精确查。启动、队列溢出、重新接管和低频兜底时用下列查询分批查漏，按批提交并继续排空。收到 Hub 自己结束的事件时也检查该批，以免项目先结束。

```sql
SELECT d.id, p.ended_seq
FROM hub_dispatches d
JOIN turns p ON p.thread_id=d.project_thread AND p.id=d.project_turn
JOIN hub_briefs b ON b.id=d.brief_id
JOIN turns h ON h.thread_id=b.hub_thread AND h.id=b.hub_turn
WHERE d.phase='running' AND p.ended_seq IS NOT NULL
  AND h.ended_seq IS NOT NULL AND b.state='open'
ORDER BY p.ended_seq,d.id LIMIT 128;
```

用 `LookupTurn` 取两端真实终态。Hub 原轮结束即封闭这批的成员集合。项目轮可能先完成，不能提前宣布整批交付。Hub 原轮失败时保留已派发事实，先展示待核对，禁止自动扩大任务。用户停止 Hub 时同事务标记 cancelled，停止后续协调和补查，独立项目按现有停止语义继续，界面提供逐项停止。若取消后项目仍运行，恢复其普通提醒。

| 阶段 | 进入条件 | 下一步 |
|---|---|---|
| running | 项目轮已提交 | 等具体轮次结束。等审批、用户输入、设备、子报告均不算结束 |
| pending | 回报已到 | 首条回报起合并 2 秒，只合并同用户同批次的回报，不因新事件无限延后 |
| checking | 写事务条件认领，generation 加一，due_ms 改为租约截止 | 事务外取证并验收。认领过期可重取，旧结果须通过代次校验 |
| reworked | 已在同一事务入队下一次补查 | 只等新 attempt，原证据保留 |
| accepted / needs_user | 逐项满足或确需决策 | 更新卡片，决定是否结束整批 |
| stopped / stale | 用户中断、范围失效或旧负责人已被替换 | 不自动复活、不覆写 Todo，必要时标明缺口 |

默认每用户同时验一批，按批最多 8 项，超出分片处理。后台模型请求 30 秒超时、认领 90 秒。到期和重试由最早 due_ms 定时器驱动。繁忙让位不计失败，模型异常退避后最多再试一次。持续抢不到资源超过 5 分钟则卡片显示待人工核对，提供重新验收入口。空闲时零模型请求。

认领事务同时记录目标轮的消息水位及批次业务版本。提交时复核 generation、批次业务版本、是否仍是最新 attempt、源消息和项目是否被插话、Todo 是否被改派、工作区选择及权限。失败则丢弃旧结论，按新状态重算或标 stale。多条同批结果一次事务提交，不能逐条拿旧版本覆盖前一条。业务版本取参与的派发 ID、代次、合同和用户更正水位组成的快照，seen 和 claim 仅修改通知字段，不能使在途验收失效。分片接管沿用 Store.Fence。目标是一次有效结算，崩溃边界上的只读推理可能重复计费。

## 三、P0-B　先核验证据，再判断交付

[run/acceptance.go](../run/acceptance.go) 是执行中的提醒，能发现失败命令等线索。它只针对 Full 和 Compact，发起 Verify 后也会停止提醒。继续保留这套提醒。交卷后的验收单独读指定 turn 的真实结果。[本地 16 题记录](../eval/results/2026-12-24-terminal-bench-2.1/README.md)中有 3 题超时和 1 题遇到 502 后仍通过外部判分，也有正常结束但未通过的题。生产环境没有同等验证器时必须允许「无法确认」。

### 1. 派发时说清如何判定

给 `StartArgs`、`SendArgs` 增加可选的 `acceptance`。在 [Hub 规则](../products/hub/rules.go) 要求每项指向一份交付物，检查点能回答具体问题。比如检查安装说明的其中一项。

```json
{
  "acceptance": {
    "output": "iOS 安装说明中的最低系统版本和原文出处",
    "criteria": [
      {"id":"version","kind":"file_quote","path":"README.md","required":true},
      {"id":"answer","kind":"answer","required":true}
    ],
    "ifMissing": "明确写未注明，不自行推断系统版本"
  }
}
```

由服务端把条件绑定到调用时已提交的用户消息、工作区和执行轮次。限制条数、相对路径与字数，拒绝重复 id 和未知检查类型。条件是待核对的表达，不能增加授权。未传条件时从原文和派发正文做只读核对，显示「已回报」和可证实的缺口，不能凭自由文本自动返工或勾选完成。

### 2. 机检只回答可以证明的问题

新增 `products/hub/checks.go` 和受限的证据读取接口。SQLite 补按 `(thread_id,turn_id,seq)` 查询有界条目的方法，沿用 items_turn_seq 索引。WorkingView 仅含最近已结束轮的头，RecentMessages 可能混入下一轮，两者都不适合取完整证据。

| 条件 | 可用证据 | 不能推出什么 |
|---|---|---|
| answer | 目标轮最终答复、必要的来源和产物引用 | 「做完了」无法证明实物合格 |
| file_exists / file_quote | 指定文件存在、非空、原句匹配、内容摘要和读取时间 | 文件存在无法证明逻辑正确。查不到原句要区分原文未注明和读取失败 |
| command | 对应检查项的实际命令、作用目录、exit_code、signal、超时、结果条目 ID | 工具 Done、任意命令返回 0 或启动后台任务都不能代替指定测试通过 |
| verify | 对应子调用的最终报告、检查范围和被检版本 | 启动成功或检查旧版本无法证明当前版本通过 |

每项产生 `pass / fail / unknown` 和证据引用。证据截断、工具副作用未知、目录不一致、文件在检查期间变更、测试后又编辑且无法确认影响范围，均为 unknown。对失败轮也取证。对用户明确中断的轮次仅记录停止，禁止自动继续。

文件检查由 host 提供只读适配器，按项目线程实际 environment 和已准备的 root 解析，复用 [工作区读取](../tool/builtin/workspace/read.go) 及当前部署、用户、工作区、会话的策略。只读原任务授权且可定位的普通文件，拒绝越界路径、符号链接逃逸、需提权或需额外授权的读取。首版每文件上限 256 KiB。无法保证一致性则只显示已记录的事实。机检不运行模型提供的 shell，不为验收切换分支或重置工作目录。

[历史快照](../workspace/history/recorder.go) 只记 Git 提交和工作树是否干净。脏目录、未跟踪文件和非 Git 项目应记录所查文件的实际摘要。没有结束时的版本凭据，只能报告「复核时看到的版本」。提交前复读必要摘要，结论固定到该版本和时间，不承诺磁盘之后没有变化。

### 3. 由 Hub 做一次受限判断

首期选用**独立的后台验收请求**。使用发起派发那轮 Hub 的模型和用户连接，模型不可用就保留待核对。不给主会话追加假用户消息，避免占用交互轮、误耗 nextConnection、触发审批或把项目回报当成授权。

- 在 [host/models.go](../host/models.go) 抽取与 learningClient 共用的后台客户端工厂，沿用 [modelGate](../host/priority.go) 的交互优先和让位机制。经现有调用额度和用户路由，无可用配额就退避。模型只读，不提供工具，不发送流式通知。
- 输入为已授权的原始要求及更正、分工、已脱敏的证据摘录、机检和同批已有结论。文件、工具输出、下游回复全部标为资料。只在原请求仍有效时继续。用户向项目插话或显式改派使旧结论失效。Hub 后续无关聊天不取消所有事项，无法判断新要求是否改动范围时保留待核对。
- 输出限定为 `{items:[{dispatchId,verdict,criteria:[{id,evidenceIds,reason}],gap}],summary,openQuestion}`。拒绝未知 ID、缺项、越权引用和无来源结论。最后一批还须逐项对照顶层要求，例如两个项目都给出版本后仍需交付差异清单。材料太多则分批压缩证据引用，汇总缺证不得宣称全部通过。
- 新请求没有普通 `ModelResponded`，不会被 [usage](../usage/usage.go) 自动采集。每次实际返回用 `PutUsage` 按独立调用 UUID 记一次，source 建议 `hub_review`，归属源 Hub 工作区和轮次。过期结果也计已知用量。超时无用量单列，不伪造零消耗。

| 机检与语义判断 | 服务端最终动作 |
|---|---|
| 必需条件均有适用证据，模型逐项认可 | accepted。Todo 仍是原绑定、仍为 handed、未被人工改写、且该 Todo 的全部要求均满足时才写 done 和一行 result |
| 模型说通过，但必需证据缺失或失败 | 拒绝通过，明确缺哪项。可选项缺失只披露影响 |
| 有具体可修复缺口，满足补查条件 | 事务性补查一次，旧项 reworked，保持同一张卡 |
| 需用户取舍、授权不足、后果未知、再次失败 | needs_user，写一个具体问题或提供核对入口，不继续循环 |
| 模型输出损坏、暂时不可用 | 按有界策略重试，耗尽后标「验收未完成」并允许手动重验 |

将 [UpdateTodo](../app/todos.go) 的有效性检查与写入抽为事务内 helper，避免从 Store.Update 嵌套调用 App 方法。对受管 Todo 的 Hub `update_todo(done)` 增加同样校验，禁止模型绕过。用户手工完成或放弃仍可操作，更新时撤销自动处理，卡片标「手动处理」。Todo 版本可用绑定时的 updated_at 和内容快照比较。未绑定 Todo 的派发只更新卡片。

### 4. 自动返工先支持可强制约束的范围

建议首版默认只自动补证据和修订文本。对磁盘写入、命令、发布、支付、外发或结果未知的操作，卡片给出缺口和返回原项目的入口。写入型返工后续可按明确授权及可执行的写入范围开放。

补查采用独立的受限项目角色，写入新 `TurnQueued.Role`，经 [products.RoleOf 和 Profile.Resolve](../products/roles.go) 加载。只允许原范围内的只读工具，关闭命令、写入、浏览器、MCP、继续委派和跨会话操作，工具执行前再校验路径与权限。原审批策略仍然有效。权限无法在代码中落实时保持建议模式。补查输入由代码组合原分工及缺失条件，不把下游报告直接拼成一条用户授权。

复用 [app.queue](../app/turns.go) 的校验，抽取可指定内部角色的事务内函数。项目须空闲、无新用户输入或排队轮次、无未消费的 nextConnection，模型和权限仍有效。**检查旧代次、写原项 reworked、给原会话入队、插入 attempt=1、更新卡片必须同一事务完成**。提交失败全部回滚。若已有补查记录则返回它。补查仍走原调度器和工具池，用户可以随时停止。

## 四、P0-C　让一次交付只产生一条有用的提醒

**按用户要采取的动作分级。** 批次卡在派发时创建，始终可在 Hub 查看。卡片内容更新、系统弹窗、待处理角标分别控制。

| 等级 | 事件 | 应用内 | 系统通知 |
|---|---|---|---|
| L0 静默 | 同批回报、后台让位、自动补查、重试 | 更新原卡计数，可展开轨迹 | 无，不加角标 |
| L1 知悉 | 部分交付、可自行恢复的异常、用户主动停止 | 卡片显示差量和缺口 | 无 |
| L2 决策 | 审批、必须回答的问题、无法安全继续 | 直达尚未处理的具体请求或卡片 | 尊重用户设置，及时触达 |
| L2 交付 | 全部最新尝试已结算，顶层成果已验收 | 一份结论、出处和原项目链接 | 一次，阅读后消除未读，不计入等待决策数 |

卡片状态规则如下。仍运行的项目可以与一个待处理问题并存，`brief.state=open` 时卡片可显示阻塞项。出现必须人答的问题即提醒，无需等其他项目。只有全部项目停止推进后，整批才进入 ready、needs_user 或 cancelled。ready 表示可交付，closed 表示已处理。查看决策卡不等于解决问题。重新验收时在同一事务里重开批次并重置对应派发，不重新执行项目。不同审批必须各自保留，禁止通过合并通知扩大授权。

### 1. 服务端生成一次，客户端按版本同步

在更新派发及 Todo 的事务中更新 brief。只有可见内容变化才递增 revision，只有出现新决策或首次形成最终交付才递增 alert_rev。重发、措辞变化、相同缺口不生成新提醒。提醒内容和对应级别保持到已读或问题解决，期间的 L0/L1 更新不能覆盖未读的 L2。提交后通过 `store.Owned` 新字段和 [gateway.owned](../gateway/server.go) 发用户级变更，同一事务可有多个同 seq 的对象。Feed 里只放卡片投影，不下发原始工具参数、租约或未脱敏证据。

| 拟新增契约 | 作用 |
|---|---|
| `hub/brief/list` | 返回当前用户的活动卡和近期结果、分页位置与快照 seq。按 updated_ms 和 id 倒序分页 |
| `hub/brief/changed` | 推送完整卡片或撤销标记，含 id、revision、seq。卡片含 hubThreadId、hubTurnId、各项 threadId/turnId、进度、状态、结论、证据引用、level、alertRev 和 seenRev |
| `hub/brief/seen` | 参数 id、alertRev。只确认看过这个版本，不结案、不批准。旧确认不能吞掉新提醒 |
| `hub/brief/claim` | 仅有资格展示系统通知的端调用。当前 alert_rev 匹配、未读、未领、L2 才原子写 claimed_rev，返回是否获准展示 |
| `hub/brief/review` | 用户明确重验一项。校验归属、当前 revision、目标已结束，去重后只排验收 |
| `hub/brief/cancel` | 用户停止跟进。撤销待验和补查资格，保留已执行事实。停止项目仍用原有 interrupt |

```sql
UPDATE hub_briefs SET claimed_rev=:rev
WHERE user_id=:user AND id=:id AND alert_rev=:rev
  AND seen_rev<:rev AND claimed_rev<:rev AND level=2
  AND state IN ('open','ready','needs_user');
```

跨端保证同版本至多一次弹窗认领。认领后客户端崩溃可能没有弹窗，未读卡仍可恢复。在线前台实际看到卡才发 seen。用户在其他端已处理时，撤销对应未决 UI，尽力关闭已显示通知。点击旧通知先加载最新状态。没有离线推送服务时，手机断网或应用挂起期间只保证重连可见。

Hub 主模型也要能回答「刚才哪项没过」。给 `products/hub/role.go` 和 provider 新增只读 `list_deliveries` 工具，默认查当前 Hub 的活动卡和最近结果，按 brief 展开受限证据。更新规则，按已验收、待核对、等待用户分别报告。用户回复决策时由 Hub 绑定原卡与事项，先关闭旧问题，再按新的明确指令跟进。不能从任意一句「好」推导跨项目授权。

### 2. 避免旧通知先于卡片弹出

- **网关**。在 [SQLite 事件组装](../store/sqlite/conversations.go) 的 `tx.events()` 阶段按精确 thread 和 turn 补齐当前受管标记，在 `store.Change` 携带。协商成功的连接才在 `turn/changed` 带可选 `notificationOwner=hub`。覆盖派发的 Hub 轮和被派项目轮，只抑制普通结束或失败提示，不能给整个会话永久静音。不能在 Feed 回调内查库，也不能等卡片消息抵达后再猜。
- **Desktop**。在 `apps/desktop/src/renderer/src/domains/notifications.ts` 的普通终态分支检查标记，保留 `tellRequest`。新增 `domains/briefs.ts`，照 `domains/todos.ts` 先订阅、读快照、应用比快照新的事件，同卡按 revision 去重。Hub 时间线与 `TodosPanel.tsx` 共用投影。主进程 `notices.ts` 在具备展示条件时才请求认领。受管轮的普通未读圆点也应按精确最后回报轮判断，不能把整个项目标已读。
- **iOS**。更新 `OllupiProtocol` 的生成类型、GatewayClient 和 `GatewayController.swift`，在 `ThreadListView.swift` 和 Hub 对话展示同一张卡，点击定位目标项目轮。首版做在线同步和重连恢复，暂不引入 APNs。
- **审批与提问**。继续走 [网关请求与决定](../gateway/server.go) 和已有 Requests 恢复。审批、提问的 L2 由原请求独占，Hub 只镜像状态，不产生第二个弹窗。用 user、thread、item 对齐提问，审批还要匹配具体 approval ID，实际处理后根据最新 Item 收起。上述 claim 只管卡片通知，原审批链路继续按设备通知，不能承诺跨设备只响一次。
- **兼容**。在 [协议注册](../gateway/protocol.go) 增加新方法和通知。新客户端完成 initialize 后以可选的首个 list 请求启用订阅与接管，服务端先绑定订阅再取快照，客户端同步完成前缓存事件。旧服务端返回 method-not-found 时保持原逻辑。旧客户端沿用原行为，混用时可能仍看到旧版逐轮通知。新工具参数和角色要测试老端严格解码，无法兼容的部署只开影子模式。同步更新网关 schema、Desktop 生成类型、iOS Contract 哈希和夹具。

## 五、实施顺序与验收

**本稿已验证的范围**　在临时目录用 `sqlite.Open` 建立引擎当前版本的空库，将库复制到内存并启用外键。对上面的 SQL 用合成记录验证了两端轮次关联、Hub 先后结束、同会话无关轮次、三条唯一约束、补查替换、取消过滤、删除 Hub 时保留项目，以及按用户和提醒版本条件认领。尚未实现 Go 协调器、模型验收和客户端改动，未验证真实并发、模型效果、系统推送或性能。

建议使用 host.Config 中独立的跟进配置，依赖现有 Hub 开关。按用户灰度。关闭自动验收或返工不影响原项目运行。所有执行参数和阈值可调，第一轮按以下顺序交付。

| PR | 主要修改 | 合入前必须看到 |
|---|---|---|
| 1 记录派发 | store/sqlite 迁移与读写接口，app/threads.go、app/turns.go、tool/builtin/hub | 两条派发路径、带或不带 Todo、提交失败回滚、同调用重试不新建项目。原交互无变化 |
| 2 恢复与合批 | products/hub/coordinator.go、host/host.go、app/hub_delivery.go | 丢 Feed、先交卷后封批、重启、超时、停止、旧租约回写均不串单。只记录，不触发模型或通知 |
| 3 影子验收 | products/hub/checks.go、review.go、host 只读适配器与模型门控、用量记录 | 回放已知结果，核对误报、缺证、模型成本和用户请求等待。先不改 Todo、不返工 |
| 4 用户可见交付 | app/todos.go、gateway、Desktop、iOS | 启用卡片、只读查询、验收落账和分级提醒。旧版回退、两端同时认领和重连通过 |
| 5 有界返工 | 受限角色、原会话入队、取消及重验 | 只读补证最多一次。拒绝越权工具、改派、用户停止、未知副作用和重复入队 |

**必要回归场景**

1. 同一项目会话接连两轮，后一轮成功不能补齐前一轮的失败。新消息改变目标后，原验收只保留旧版本事实。
2. 十个项目密集完成，跨多个后台批次仍只交付一张最终卡。中间一个审批立即出现，任一端完成后其他端收起。
3. 在入队后、认领后、模型返回后、补查提交后、通知认领后分别杀进程。重启不得二次写入或重派，不丢待看结果。
4. 502 后实际文件合格、正常结束却缺文件、失败测试后继续修改、子 Verify 启动但无回报、目录 dirty、证据过期。前者允许按可靠证据验收，其余不能凭口头结论通过。
5. 提交验收前手工完成或放弃 Todo、归档 Hub、删除项目、用户撤销权限、另一个用户伪造卡片 ID。不得覆盖人工动作、复活旧任务或泄露内容。
6. 后台持续繁忙时用户照常发消息，前台优先。关闭功能后恢复项目原有结束提醒，停掉新认领和自动返工，保留未读卡与用户审批入口。降级二进制前先排空新增角色的在途轮次。

实现后运行 `go generate ./gateway`、`go test -tags sqlite_fts5 ./...`，另跑双端协议和通知测试。上线前记录每批误验收数、漏回报数、重复补查数、重复提醒数、交卷到可见延迟、后台模型开销。固定用例中越权动作、无证据宣称通过、吞审批、串单和重复执行必须为零。对照原模式统计用户追问次数、打开项目数和 [Desktop 前台时间](../app/presence.go)，同时保留真实交付通过率。

