# RSI：从自身轨迹学习（设计草案）

> 这是引擎的内部设计草案，不是对外文档。定稿后再按 `CLAUDE.md` 的约定同步到 ollupi-docs。
>
> 范围：只使用 agent 自己的执行轨迹和用户的真实反应，不把 `eval/`、Terminal-Bench 或任何公共 benchmark 当作目标函数。`eval/` 可以继续做工程回归，但不进入本闭环的分数。
>
> 实现状态：M0 已落地——`store/sqlite/migrations/0035_turn_snapshots.sql`、`workspace/history/`、`run` 的通用 `Lifecycle`、`host` 装配；快照只记 commit + clean（dirty 不存内容）。M1 已落地——`internal/rsi/`、`bench.sqlite` 的 `turn_outcomes`、纠正路径摘要、启发式分类器、`ollupi-rsi label/report/task/replay`。M2 已落地——`snapshot.Materialize/Diff`、`task_cards`、`ollupi-rsi task/replay`（外部 headless engine）、checks 与判分。M3 已落地——`lessons`、从纠正提炼候选、从纠正生成 checks 草稿、相似任务交叉验证、带/不带配对回放、三态与状态流转、`ollupi-rsi lesson/checks`；M4 已开始——`lesson -apply/-unapply` 把 active lesson 写回 memory（人审 + 相似任务门槛），skill 提案未做。

## 1. 目标与非目标

**目标**：同一个用户、同一批项目里，agent 越做越好。衡量的是同类任务上的纠正率、返工率和成本，不是公共题分数。

**非目标**：

- 不做权重训练或微调。
- 不让 agent 自己出题、自己判分。
- 不让 agent 改自己的评测器、测试或权限规则。
- 不先改全局 prompt 和 Go 代码；先把 memory / skill 的“提炼—验证—淘汰”跑通。

## 1.5 边界：运行时 vs RSI

**运行时**（`run`、`host`、`store`、`agent`、`gateway`）只负责把工作做好并留下可回放的记录：

- 对话历史（已有）；
- 工作区 history（`turn_snapshots` 里的 commit + clean）：这是产品能力，可用于 compare / audit；dirty 的内容不另存。
- 通用的 turn 生命周期（start/end），不包含任何 RSI 概念。

运行时**不 import RSI**，不知道 task、lesson、label 是什么。

**RSI**（`internal/rsi` + `cmd/ollupi-rsi`，独立 CLI/进程 + 独立 `bench.sqlite`）是消费者。顶层的 `bench/` 是性能压测，不是这里：

`workspace/history/` 保留层级：history 是 workspace 领域的一部分，单独叫 `history` 会丢掉“哪个工作区”的语义。

- 只读运行时的会话状态和 history；
- 自己存 `turn_outcomes`、`task_cards`、`lessons`；
- replay 用真实的 engine binary 在临时工作区跑，不调 `run` 内部；
- 产出 lesson 候选；唯一写运行时的操作是 `lesson -apply` 写 memory，且要人审。

**依赖边界**：RSI 的生产代码只 import 数据契约（`store`、`account`、`conversation`、`memory`）和 `pkg/`（快照格式、sqlitedb 等），不 import `agent`、`app`、`host`、`gateway`、`run`、`schedule`、`tool`、`prompt` 等实现包；`internal/rsi/decoupled_test.go` 扫一遍 import 把这条规则钉住。快照的读写格式抽在 `pkg/snapshot`：运行时写、RSI 读，双方都不依赖对方。

**为什么**：agent 的模型循环保持干净；RSI 可以换、可以并行多个；RSI 的 bug 不会影响对话；replay 测的是真实二进制；workspace history 本身也是产品功能（undo、审计、对比）。

## 2. 闭环

```
每一轮
  ├─ turn 开始快照 ─┐
  ├─ turn 结束快照 ─┴─→ 结果标注（accepted / corrected / failed / unknown）
  │                         │
  │                         ├─→ 任务卡（初始快照 + 消息 + 参考终态 + 检查）
  │                         │        │
  │                         │        └─→ 回放 / 对照
  │                         │                 │
  │                         └─→ lesson ←──────┘
  │                              （memory / skill / workspace instruction）
  │                                   │
  └───────────────────────────────────┴─→ 应用 / 淘汰 → 未来任务上的指标
```

三个原则：

1. **用户的纠正就是标准答案。** 不另造评分标准。
2. **时间切分。** 旧任务用来提炼，新任务用来验证；提议者永远看不到验证集。
3. **一次一个变量。** 一条 lesson、一个 skill、一处指令；能回滚。

## 2.5 两条轨道：执行效率 vs 任务能力

RSI 要优化什么，不能只有一个分数。至少分两条轨道；它们共用快照、标注、任务卡和回放，但记分板和节奏分开。

| | 执行轨道 | 能力轨道 |
|---|---|---|
| 典型问题 | 工具用错、工具本身不好、工具描述/prompt 太绕、重复读、空转、上下文管理差 | 规划/决策差、长程任务拉垮、领域工具缺失、模型不够聪明 |
| 频率 | 每轮都有 | 低频、高价值 |
| 度量 | token、调用数、失败调用率、重复读率、时延、缓存命中 | 任务成功率、纠正次数、轮次到接受、产物质量 |
| 改法 | 工具描述/实现、prompt、agent 设计 | 加领域 skill/工具、plan/verify 子代理、模型路由；仍不行 → 能力题库/后训练素材 |
| 节奏 | 周 | 月 |
| 风险 | 低、可回滚 | 高、容易归因错 |

**先做执行轨道**：高频、便宜、可量化、低风险，而且能把快照/回放/标注的基础设施跑通。但执行轨道的提升有天花板，不能拿它冒充“agent 变聪明了”。

**能力轨道单独建题库**：低频高价值，人工确认，rubric + 产物；不参与自动 prompt 搜索；用来决定“agent 层能不能解 / 要不要换模型 / 要不要后训练”。

### 2.5.1 失败归因

每个失败先分到四层，按“便宜先修”的顺序：

1. **信息**：agent 有没有拿到？没拿到但能读到/搜到/问到 → 先修探索/提问；根本不存在 → 任务问题，不是 agent 问题。
2. **工具**：该有的工具/技能有没有？没有 → 加 skill 或工具；有但用错 → 修描述/prompt；坏了 → 修实现。
3. **策略**：计划、分解、验证、何时停？→ plan/verify 子代理、checkpoint、workspace instruction；模型仍然不会 → 能力问题。
4. **模型**：信息、工具、脚手架都给了还是不行 → 能力题库/后训练素材，不要用 prompt 硬补。

只有 1–3 层的问题进 agent 层 RSI；第 4 层进能力题库，单独评估。归因本身可以先由模型给建议，但要有证据（轨迹里的具体决策点），并且用户可改。

### 2.5.2 工具集合的边界

- 工具越多，定义占的上下文越多、选择越难；不要用“堆工具”解决领域问题。
- 优先用 skill 打包领域流程（脚本 + 说明），按需 `activate_skill`；ollupi 已有 deferred tools / skills，正好。
- 新工具的判断标准：它在真实任务上降低了失败率/调用数，而不是“看起来更全”。

### 2.5.3 后训练素材

- 不要存 100 轮原始 transcript；切“决策点 + 纠正 + 可验证结果”，才是训练数据。
- 能力题库要 holdout：不能拿来调 prompt，否则又变成 smoke。
- 单用户数据量有限；先收集，不急着训练；模型路由（强模型做规划、便宜模型做执行）通常比后训练更划算。

## 3. 数据模型

`turn_snapshots` 留在运行时主库（`store/sqlite/migrations/0035_turn_snapshots.sql`，M0）：它是工作区 history，不是 RSI 数据。`turn_snapshot_roots`（0036）记下这一轮实际跑在哪个目录，给回放用。

`turn_outcomes`、`task_cards`、`lessons`、`lesson_uses`、`skill_proposals` 放在独立的 `bench.sqlite`，由 `internal/rsi` 自己迁移，**不进 `store.Store`**；否则运行时的接口会被 RSI 污染，RSI 的 bug 也会碰主库。

删除会话时快照、标注、任务卡随会话级联删除；lesson 的 `source_turn` 置空而不是删掉文本（用户仍可单独 forget）。

```sql
-- 一轮开始/结束的工作区状态。phase = 'start' | 'end'。
CREATE TABLE turn_snapshots (
  thread_id   text NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  turn_id     text NOT NULL,
  phase       text NOT NULL CHECK (phase IN ('start', 'end')),
  hash        text NOT NULL,              -- 即 commit（沿用旧列名）
  head        text NOT NULL DEFAULT '',   -- 非 git 为空
  branch      text NOT NULL DEFAULT '',
  dir         text NOT NULL,              -- 保留但为空（内容在仓库里）
  replayable  integer NOT NULL DEFAULT 0,
  at          datetime NOT NULL,
  PRIMARY KEY (thread_id, turn_id, phase)
);

-- 这一轮实际跑在哪个目录。仓库型工作区的 root 为空，运行时按环境
-- 解析出托管 checkout；记在这里，回放才知道打开哪。
CREATE TABLE turn_snapshot_roots (
  thread_id text NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  turn_id   text NOT NULL,
  phase     text NOT NULL CHECK (phase IN ('start', 'end')),
  root      text NOT NULL DEFAULT '',
  PRIMARY KEY (thread_id, turn_id, phase)
);

-- 以下表在 bench.sqlite，不在运行时主库。

-- 一轮的结果。M1 已实现这张表。
CREATE TABLE turn_outcomes (
  turn_id      text PRIMARY KEY,
  thread_id    text NOT NULL,
  user_id      text NOT NULL,
  label        text NOT NULL,             -- accepted | corrected | failed | unknown
  confidence   real NOT NULL DEFAULT 0,
  evidence     text NOT NULL,             -- JSON：status、nextTurn、messageClass、workspaceChanged、paths、end、nextStart
  layer        text NOT NULL DEFAULT 'unknown', -- information | tool | strategy | execution | model
  labeled_at   datetime NOT NULL
);

-- 从真实任务生成的可回放任务。M2 已实现。
CREATE TABLE task_cards (
  id             text PRIMARY KEY,
  source_turn    text NOT NULL,
  thread_id      text NOT NULL,
  user_id        text NOT NULL,
  kind           text NOT NULL,            -- correction | regression | failure
  track          text NOT NULL,            -- execution | capability
  split          text NOT NULL,            -- train | test | holdout
  initial_turn   text NOT NULL,
  initial_phase  text NOT NULL,            -- start
  initial_hash   text NOT NULL,
  reference_turn text NOT NULL,
  reference_phase text NOT NULL,           -- start（用户改后）或 end（被接受）
  reference_hash text NOT NULL,
  messages       text NOT NULL,            -- JSON，用户消息（不含纠正本身）
  checks         text NOT NULL,            -- JSON，测试命令 / 文件断言 / rubric；draft 为 []
  status         text NOT NULL,            -- draft | approved | retired
  created_at     datetime NOT NULL
);

-- 一次 replay。M2 已实现。
CREATE TABLE replay_runs (
  id          text PRIMARY KEY,
  task_id     text NOT NULL,
  engine      text NOT NULL,
  exit_code   integer NOT NULL,
  stdout      text NOT NULL,
  stderr      text NOT NULL,
  diffstat    text NOT NULL,
  lesson_id   text NOT NULL DEFAULT '',    -- 这一侧带哪条 lesson；基线为空
  variant     text NOT NULL DEFAULT '',    -- without | with lesson
  checks      text NOT NULL DEFAULT '[]',   -- CheckResult[]
  checked     integer NOT NULL DEFAULT 0,
  passed      integer NOT NULL DEFAULT 0,
  score       real NOT NULL DEFAULT 0,
  started_at  datetime NOT NULL,
  finished_at datetime NOT NULL
);

-- 从纠正里提炼出的一条可复用经验。M3 已实现，与
-- internal/rsi/migrations/0005_lessons.sql 一致。
CREATE TABLE lessons (
  id           text PRIMARY KEY,
  task_id      text NOT NULL,             -- 从那道 task card 切出来的
  source_turn  text NOT NULL,
  thread_id    text NOT NULL,
  user_id      text NOT NULL,
  workspace_id text NOT NULL DEFAULT '',
  kind         text NOT NULL CHECK (kind IN ('preference', 'decision', 'procedure', 'skill')),
  scope        text NOT NULL CHECK (scope IN ('global', 'workspace')),
  text         text NOT NULL,
  trigger      text NOT NULL DEFAULT '',  -- 何时适用：默认是原始请求
  evidence     text NOT NULL CHECK (json_valid(evidence)), -- JSON：turn、下一轮、原话、改动文件、两端 hash
  status       text NOT NULL CHECK (status IN ('candidate', 'active', 'retired')),
  confidence   real NOT NULL DEFAULT 0,
  created_at   datetime NOT NULL,
  applied_at   datetime,
  retired_at   datetime,
  memory_id    text NOT NULL DEFAULT '',  -- 写回后的 memory；空=未应用
  similar_tasks integer NOT NULL DEFAULT 0,    -- 验过的相似任务数
  similar_improved integer NOT NULL DEFAULT 0  -- 其中 improved 的
);

-- 一条 lesson 被召回后的结果，用来淘汰没用的经验。未实现。
CREATE TABLE lesson_uses (
  lesson_id  text NOT NULL,
  turn_id    text NOT NULL,
  outcome    text NOT NULL,               -- accepted | corrected | failed | unknown
  at         datetime NOT NULL,
  PRIMARY KEY (lesson_id, turn_id)
);

-- 待用户采纳的 skill。未实现。
CREATE TABLE skill_proposals (
  id          text PRIMARY KEY,
  lesson_id   text,
  package     text NOT NULL,              -- JSON，skill.Package
  status      text NOT NULL,              -- proposed | accepted | rejected
  created_at  datetime NOT NULL
);
```

快照不另存内容：数据库只记 commit。`turn_snapshots.hash` / `head` 都是那个 commit（`hash` 沿用旧列名），`dir` 保留但为空；内容在仓库里，回放用 `git worktree add <commit>` 恢复。工作区不干净（tracked 改动或 untracked 文件）时 `replayable = 0`，这一轮不能作为 benchmark 的起点。

## 4. 快照

快照就是“这一轮开始/结束时是哪个 commit、树干不干净”，不复制文件。

### 4.1 落点

- 开始：`run/run.go` 的 `Runner.Run`，在 `PrepareWorkspace` 之后、第一次 `s.prepare` 之前。此时 `s.workspace.Root` 已经是最终的工作区。
- 结束：`run/end.go` 的 `finish`（正常完成）；`Run` 返回错误/取消时用一个 15 秒的 `context.WithoutCancel` 兜底。用户中断和 scheduler 超时走 `app.SetBeforeEnd` / `schedule.Work.BeforeEnd` -> `host.turnEnd`，也会拍 end。**end 是可替换的**：中断请求可能在拍完快照后被取消，这一轮继续跑，真正的结束（或下一次中断）会用 `TakeEnd` 覆盖成当时的 commit；start 仍然只记第一次。
- 失败归属：scheduler 记录失败时带的是 worker 实际运行的那个 turn id（`run.EndTurn`），后来成为活动轮的排队 turn 不会被误标为 failed。
- 续跑：如果 `turn_snapshots(start)` 已存在，不覆盖；不另记 `resumed`。

`run.Deployment` 增加一个可选的：

```go
type Lifecycle interface {
    TurnStarted(ctx context.Context, th store.Thread, ws account.Workspace, turn string) error
    TurnEnded(ctx context.Context, th store.Thread, ws account.Workspace, turn string, status conversation.End) error
}
```

`host.New` 用 `environment.Boxes.In(ctx, user, env)` 拿到 `sandbox.Box`，实现里只用 `Box.Run`（git 命令），不直接碰本机路径；这样本地和远端环境走同一条路。

### 4.2 命令

```text
git --no-optional-locks rev-parse --show-toplevel
git --no-optional-locks rev-parse --verify HEAD
git --no-optional-locks rev-parse --abbrev-ref HEAD
git --no-optional-locks status --porcelain
```

`--no-optional-locks` 避免 `git` 在并发 turn 里抢 index 锁。`status --porcelain` 非空（含 untracked）就是 dirty，`replayable = 0`。

### 4.3 边界

- 非 git 工作区：没有 commit，`replayable = 0`；RSI 不能用它开题。
- dirty 开始：tracked 改动或 untracked 文件都会让 `replayable = 0`；只有 clean 的 commit 才是 benchmark 的起点。
- dirty 结束 / 修正未提交：end 记当前 commit 但不可回放；下一轮起点也不 clean，因此这条修正要先把 fix commit 才能成题。
- hub / scratch 工作区：不记，RSI 只针对项目工作区。
- 快照失败：git/读取失败时记空 commit、`replayable = 0`；store 或 box 打不开时记 `slog`、这一轮不写快照。两种情况都**不能影响这一轮**。
- 远端环境：`Box.Run` 在沙箱里执行；如果 provider 不支持 git，标不可回放。

## 5. 结果标注

### 5.1 五类信号

| 信号 | 判定 | 权重 |
|---|---|---|
| 用户改了 agent 碰过的文件 | `end(N)` 与 `start(N+1)` 的 diff 非空，且路径在 agent 写过的文件里 | 最强 |
| 下一句是纠正 | 分类器：纠正 / 新任务 / 认可 / 追问 | 强 |
| 同一请求再次出现 | 与上一轮任务的相似度高，且上一轮失败/被纠正 | 强 |
| 中断 / 失败 | `TurnEnded` 为 `interrupted` / `failed`，或 agent 明确说做不到 | 中 |
| 无信号 | 用户继续别的事，没有改动、没有纠正 | 弱（accepted） |

没有下一轮、没有改动、也没有明显认可：`unknown`，不硬猜。

### 5.2 用户改过的文件

这是最可信的信号，也是 lesson 的来源：

```text
correction(N) = diff( end_snapshot(N), start_snapshot(N+1) )
```

- 只看 agent 在这一轮写过的路径：`ToolCall.Prepared` 里的文件 diff、`edit_file`/`write_file` 的参数、`ToolResult.Artifacts`。
- 用户改了 agent 没碰过的文件：不算纠正，算新工作。
- 用户把 agent 的改动全删了：算纠正，且是最强的负面信号。
- 用户只改了格式/注释：`corrected` 但 `confidence` 低，不一定要提炼 lesson。

现在的“路径摘要”：`end` 与 `next start` 是两个 commit 时，`ChangedPaths` 用 `git diff --name-only` 给出变更文件列表；两个状态任意一侧不是 commit（dirty）就没有 diff。完整内容 diff 用 `git diff <commitA> <commitB>`，不需要物化。

### 5.3 分类器

M1 先用关键词启发式给下一句用户消息打标（`internal/rsi/classify.go`）：

- 输出：`correction | acknowledgment | question | other`；命中不了就是 `other`，不硬猜。
- 不把 agent 的“我完成了”当证据。
- M1 的弱接受是“没改文件 + 用户继续别的事”，`confidence` 只给 0.4；报告里带 class，方便过滤。
- 以后换成便宜的模型（或 `learn` 模型）时，接口不变；每 20 条抽一条让用户校准，用户的覆盖是最终标签。

### 5.4 落点

- `app` 不知道标注：它只写对话历史。`ollupi-rsi` 用只读连接扫主库，找到同一 thread 的上一轮和下一轮的 start 快照，写自己的 `bench.sqlite`。
- labeler 是一个独立的 bench 子命令，可定时跑，也可在桌面端打开时跑；不阻塞对话。
- 标注结果通过 `ollupi-rsi report` 或桌面端读 `bench.sqlite` 展示；用户可改。

### 5.5 什么算一个值得学的 case

不是每个 `corrected` 都值得做任务。按“从自己的 agent 轨迹造题”的筛法，一条轨迹要同时满足：

- 用户明确说过产出不理想，返工后结果有明显变化；
- 多轮交互，agent 在该问题上有长程轨迹；
- 困难不是“用户信息没给全”造成的：能定位一个具体、看似合理的错误决定，仅凭犯错前的信息，解题者有机会发现或避免；
- 有明确的输入、交付物、可检验的好坏标准。

前两条从 `turn_outcomes` 和 trace 里算；第三条要比较“纠正内容”和“犯错前已有的上下文”——如果用户是在补充新要求，那不是可学的错误，是新任务；第四条看有没有测试、文件断言或可判分的交付物。

给每个候选打一个 `case_score`（0–1），只有高分的才进任务卡；低分的留在报告里，不做 lesson。

### 5.6 切哪一段

不要拿整个 turn 做任务。切“犯错前一刻 → 不满意产物”这一段：

- 起点：agent 做出那个错误决定之前的状态，通常是某个工具调用之前。
- 终点：它产出用户不满意的结果的那一刻。
- 找法：把 agent 的最终 diff 和用户的纠正 diff 对齐，找最早一个“导致用户后来要改的文件/状态”的工具调用或回答；切在它之前。
- 如果错误是“没读文件就改”“没跑测试就说完成”，切在第一个该读/该跑却没有的调用之前。

这样任务更短、信号更集中、回放更便宜。一个 turn 里有多个错误，就切多个任务，不要混在一起。

### 5.7 可学性

- 纠正必须能由犯错前的信息推出：用户说“用 pnpm 不是 npm”，而项目里已有 `pnpm-lock.yaml`，这是可学的；用户说“其实我还要一个导出 CSV 的功能”，这是新任务。
- 不可学的纠正标 `new_task`，不进任务卡，避免把“读心术”当能力。
- 如果同一个纠正反复出现，说明它不是一次性需求，可以升级为 workspace instruction 或 skill 候选。

## 6. 任务卡

### 6.1 来源与生命周期

- 只有 clean 开始的 turn 才能成题：起点是一个 commit；dirty 的 start 直接跳过，`task` 会说明原因。
- `corrected`：初始 = 这一轮的 start commit；参考 = 下一轮的 start commit。用户的 fix 必须已提交；下一轮起点 dirty 时不成题。
- `accepted`：初始 = start commit；参考 = end（若 end 也是 clean commit），否则参考就是 start，没有 diff，检查需手写。
- `failed`：同 corrected，但按失败轮处理。

生命周期：

```
draft → approved → retired
```

- **draft**：从 5.5 的候选切出来。一轮只能有一张卡（`task -turn` 重复会被拒绝，并告诉已有卡的 id）。
- **approved**：一个实际回放能复现失败之后，人确认检查是对的（`task -approve <id>`）。`reproduced` 这个中间态还没做成独立状态；目前用「回放后打分」代替。
- **retired**：模型稳定通过、纠正不再出现，或检查被证明误杀/漏判（`task -retire <id>`）。

一个任务只测一个决策。如果一个大任务 A 需要 B、C、D，而 agent 连 B/C/D 单独都做不对，先做 B/C/D 的题；不要为了“长程”把几个难点捆在一起，信号会太稀疏。

### 6.2 检查

M2 的 check schema：

```json
[
  {"kind": "command", "name": "tests", "argv": ["go", "test", "./..."], "cwd": ".", "timeout": 300},
  {"kind": "file", "name": "no debug print", "path": "main.go", "contains": "run()", "absent": "fmt.Println(\"debug\")"},
  {"kind": "file", "name": "new doc", "path": "docs/rsi.md"}
]
```

- `command` 在 worktree 里跑，exit 0 为通过；`cwd`/`argv` 不接受 shell 展开。
- `file` 读 worktree 里的路径；`equals` / `contains` / `absent` 可以组合，全部成立才通过；只给 `path` 表示“文件存在且可读”。路径不能越出 worktree。
- 分数 = 通过数 / 总数；`checks = []` 表示未判分（`checked=false`），不是通过。
- 用 `task -checks <file>` 在创建时附上；`checks -task <id>` 从用户的纠正生成草稿：移除的行 → `absent`，新增的行 → `contains`，新建的文件 → 存在性。默认只打印，`-write` 才落库，已有 checks 需 `-force`。
- 草稿只是第一版断言：一行原文不等于语义，可能过严或过松，人审后再写。
- 检查输出和 engine 输出都会截断（检查 8K、engine 32K runes），只留头尾；完整日志不另存。

旧的检查描述（命令/文件断言/rubric）保留如下。

按优先级：

1. **项目测试**：从 manifest 推断命令（`go test ./...`、`pnpm test`、`pytest`、`make test`），跑一次；用通过数/总数做部分分。
2. **文件断言**：参考 diff 里改过的文件必须存在，且关键行/符号出现；不做逐字节相等。
3. **回答断言**：问答类任务，从参考回答里抽事实，检查新回答是否包含。
4. **judge**：以上都不够时，用 pairwise 对比参考终态；交换顺序、给 rubric、要求引用证据。judge 不能是唯一的分数。
5. **oracle 检查**：参考终态本身必须能过这些检查；否则是检查写错了，不是 agent 错了。
6. **过度提示检查**：题面不能包含纠正、期望文件、答案或未来提交；工作区里不能有修复后的 commit/remote。发现提示就删掉，否则测的是“读题”不是“解题”。

测试文件加 sha256；检查脚本在工作区之外，agent 不可读、不可写。

### 6.3 切分

- `train`：`D` 之前的任务，给提议者看。
- `test`：`D` 之后的任务，只给评测看。
- `holdout`：最近 N 个任务，锁定；只在里程碑跑。
- 去重：按任务文本 + 改动文件聚类，同一类失败只留一两个。

### 6.4 人工确认

任务卡生成后是 `draft`；用户确认“检查是对的”才 `approved`。检查是标准答案，不能由 agent 单独决定。

人的时间花在筛 case 和确认检查上，不花在跑评测上；跑、读轨迹、写报告交给 agent。这是这个闭环能不能长期跑下去的关键。

## 7. 回放

### 7.1 命令

```bash
ollupi-rsi task -turn <turn> -split train -track execution -checks checks.json
ollupi-rsi task -list

# 从用户的纠正生成 checks 草稿；看一遍再加 -write
ollupi-rsi checks -task <id> [-write] [-limit 12]

# engine 是你信任的 headless 入口；RSI 只准备 worktree 和 instruction。
# 仓库型工作区的 root 为空；快照里记了实际 checkout，-repo 可手动指定。
ollupi-rsi replay -task <id> -engine /path/to/eval [-repo <checkout>] -- -out result.json
```

`snapshot.Materialize(repo, snapshot.Ref{Commit}, dest)`（`pkg/snapshot`）用 `git worktree add --detach <commit>` 恢复成一个干净的 worktree；`RunReplay` 在 worktree 里启动 engine，把 `OLLUPI_INSTRUCTION` 设成 task 的 messages，记录 exit code、stdout/stderr 和 `git diff --stat`/`status`，然后在同一个 worktree 里跑 checks，算 `passed/total`，写 `replay_runs`。模型、sandbox、审批都由 engine 自己决定，RSI 不硬编码。

- 临时目录恢复初始快照：`snapshot.Materialize` 只做 `git worktree add --detach <commit>`；没有 diff/untracked 要 apply。
- 回放目录：`rsi.RepoFor` 先看工作区自己的 `Root`，为空则用快照行里记的 checkout（`turn_snapshot_roots`），再不行要求 `-repo`——GitHub 导入的项目不会把平台相关的 checkout 路径写进工作区。
- 用同一个模型、同一套工具、同一个 sandbox 跑任务消息；用户是干净的（没有记忆/技能），或使用记录下来的 memory/skill 快照；候选 lesson 作为唯一变量注入：以 `=== lesson ===` 段追加到 `OLLUPI_INSTRUCTION`，同时作为 `OLLUPI_LESSON` 环境变量传入。
- agent 结束后，检查脚本在**另一个副本**里跑，或只读挂载；agent 不能看到检查。
- 每个任务跑 3 次；记录 token、调用数、时间、最终 diff 和回答。

### 7.2 分数

```json
{
  "task": "…",
  "candidate": "…",
  "trials": 3,
  "tests": {"passed": 7, "total": 10},
  "paths": 0.8,
  "judge": 0.6,
  "cost": {"input": 12000, "output": 900, "calls": 14, "minutes": 6},
  "replayable": true
}
```

先看 tests，再看 paths/judge，最后看 cost。测试通过但成本翻倍，也算退步。

### 7.3 对照

- 同版本、同任务跑 3 次，先量噪声底。
- 候选 vs 基线，配对比较；按 bootstrap 给每个任务的 delta 和整体区间。
- 只接受“下限 > 0 且大于噪声”的改动。
- 故意做一个变差的版本（去掉“先读再改”），如果评测分不出，说明检查太弱，先修评测。

### 7.4 先看轨迹，再看分数

评测工程的本质是看轨迹。每个结果必须带源轨迹片段：`prompt_calls` 的 system 分片、消息、关键工具调用、决策点、用户的纠正 diff。报告先展示这一段，再给分数；否则只会看到数字，不知道怎么改。

- 失败：定位到具体的错误决定，问“仅凭当时的信息能不能避免”。
- 通过：检查是不是题面提示过多、环境太宽松。
- 误杀：轨迹做对了但检查判错，先修检查。
- 成本：时间花在哪些步骤上，哪些是重复或空转。

## 8. lesson

### 8.1 输入

- task card 的两端：`initial`（本轮 start）与 `reference`（纠正时是下一轮的 start）。
- 用户改过的文件：`ChangedPaths(本轮的 end commit, reference commit)`；两侧都必须是 commit。
- 用户的原话：`reference` 轮的第一条 user message。
- 原始请求：`InitialTurn` 的第一条 user message，成为 `trigger`。

### 8.2 输出

`lessons` 表（`internal/rsi/migrations/0005_lessons.sql`）：

| 字段 | 含义 |
|---|---|
| `task_id` / `source_turn` | 来源任务与原 turn；一条 lesson 必须有证据 |
| `kind` | `preference` / `decision` / `procedure` / `skill` |
| `scope` | `global` / `workspace` |
| `text` | 规则本身 |
| `trigger` | 什么时候适用 |
| `evidence` | JSON：turn、下一轮、原话（含 item id）、改过的文件、两端 hash |
| `status` | `candidate` → `active` / `retired` |
| `memory_id` | 写回后的 memory；空表示未应用 |
| `similar_tasks` / `similar_improved` | 交叉验证过的相似任务数 / 其中 improved 数 |

```bash
# 从纠正任务切一条候选；-text/-kind/-scope/-trigger 可手工覆盖
ollupi-rsi lesson -task <task-id>
ollupi-rsi lesson -list [-status candidate|active|retired]
```

提炼规则：

- 默认 `text` **逐字**复制用户的纠正（过长截到 600 字），不编造规则。
- `kind` 用关键词猜：`不要/别用/以后/永远/统一/一律/习惯/偏好` → `preference`；`决定/选择/改用/换成/就用` → `decision`；有改动文件 → `procedure`；否则 `preference`。
- `scope` 只有在出现 `全局/所有项目/所有仓库` 时才 `global`，否则 `workspace`。
- 猜错用 flag 覆盖。启发式故意不做“提炼成一句规则”，因为那一步需要人审；先保证证据可追溯到 turn 和原话。
- 一条只讲一个可复用的点；不写任务特有的文件名、数值、一次性进度；不把密码、令牌、私人数据写进 lesson。

### 8.3 验证

```bash
# 同一个 task、同一个 engine，跑两次（不带 / 带 lesson），各 -runs 次
ollupi-rsi lesson -verify <lesson-id> -engine /path/to/engine -runs 3 -- -out result.json

# 再拿 3 个相似任务交叉验证
ollupi-rsi lesson -verify <lesson-id> -engine /path/to/engine -runs 3 -similar 3
```

lesson 以 `=== lesson ===` 段追加到 `OLLUPI_INSTRUCTION`，并作为 `OLLUPI_LESSON` 环境变量传入；engine 不需要改协议。

判据是 checks 通过率（`passed/total`）的平均值：

| 结果 | 状态 |
|---|---|
| 带 lesson 更高 | `improved` |
| 更低 | `worse` |
| 相同 | `no change` |
| 任一侧没有 checks | `inconclusive`，这一题不计分（exit code 不够格当判据） |

- 汇总规则：源任务 `improved` 且任何一题都不过 `worse` → `active`；任何一题 `worse` → `retired`；否则保持 `candidate`。
- 相似任务怎么选（`internal/rsi/similar.go`）：同一用户的其他 `correction` 卡（跳过 holdout），最多看 50 张；分数 = 改动文件 Jaccard 与请求词重叠各一半；有共同文件或词重叠 ≥ 0.35 才算候选。无共同文件、无语义检索，是个粗糙但可解释的启发性方法。
- 相似结果记在 `lessons.similar_tasks / similar_improved`，供应用前的门槛使用；`worse` 会直接淘汰。
- 单次运行只是噪声：`-runs 3` 才值得相信。每次运行都写 `replay_runs`（`variant` = `without` / `with lesson`，`lesson_id` 指回 lesson），可以回看轨迹和 diff。

### 8.4 应用

写回只做 memory（skill 提案未做）。`lesson -apply` 是 RSI 对运行时库的**唯一写操作**，必须同时满足：

- `status = active`；
- 至少在一个相似任务上验过（`similar_tasks > 0`），除非 `-force`；
- lesson 的 `kind` 不是 `skill`（skill 不能当 memory 写）；
- 同一 place 里没有同名 topic（用 `-topic` 另起一个）。

```bash
ollupi-rsi lesson -apply <id> [-topic <title>] [-force]
ollupi-rsi lesson -unapply <id>
```

- `topic` 默认取用户改过的第一个文件名，否则取请求前几个词；`text` 1–4000 字。
- 同一个 lesson 重复 apply 会更新同一条 memory（`lessons.memory_id` 记住它）；用户已经遗忘的那条不会被重新唤醒。
- 它直接写 `store.sqlite`：如果 app 正在跑，新 memory 在下一次 recall 读时生效，桌面端可能要刷新；`-unapply` 走 `memory.Forget`，不物理删除。
- skill / workspace instruction / prompt 仍是人审后手工落地：

| 类型 | 路径 | 门槛 |
|---|---|---|
| skill | `skill_proposals` → 用户采纳 → `SetSkill` | 必须人审；带版本和回滚；未实现 |
| workspace instruction | 提议一段 diff 到 workspace 设置 | 人审；未实现 |
| prompt | 开发评审，提交到 `prompt/text/` | 人审 + 发布 |

agent 不能直接写 skill：`skill/set` 是客户端 RPC，`tool/builtin/skills` 只读。`skill_proposals` 只是提案。

### 8.5 淘汰

- 配对回放变差：自动 `retired`；已应用的 memory 不会被自动删掉，需要 `-unapply`。
- 人工淘汰 / 恢复：`ollupi-rsi lesson -retire <id>` / `-activate <id>`；`-unapply` 遗忘写出的 memory。
- 主题重复、长期没被召回，还没实现 `lesson_uses` 统计；先用 `-list` 人看（它列出 `similar 改进/检查` 和 memory id）。

## 9. 指标

按 workspace / 任务类型分开看，不要只给一个总数：

- `corrected_rate`：有用户纠正的任务占比（主指标，越低越好）。`ollupi-rsi report` 已算“已判定的轮次里 corrected 的占比”；按 workspace / 任务类型分组还没做。
- `rework_rate`：同一请求在 N 天内再次出现的占比。
- `accepted_rate`：无纠正、无返工、正常结束的占比。
- `failed_rate`：失败 + 中断。
- `unknown_rate`：没有信号的占比；太高说明数据不够，不是“变好了”。
- `lesson_lift`：召回该 lesson 的任务 vs 匹配的未召回任务。
- `cost_per_task`：token、调用数、时间。
- `judge_human_agreement`：自动标注/判分与用户校准的一致率。
- `test_retest_delta`：同版本同任务的波动。
- `reproduced_rate`：draft 里能复现预期失败的占比；太低说明题太简单或提示过多。
- `case_yield`：每 100 条轨迹能产出多少个 `approved` 任务；太低说明切法或标注有问题。

北极星不是“学了多少条 lesson”，而是**同类任务的纠正率和返工率下降**。

## 10. 统计

- 每任务 3 次，配对比较；bootstrap 区间。
- 单用户样本少：只追大效应，优先修重复犯的错；不要拿 10 个任务的一两次波动下结论。
- 验证集按时间切，提议者不可见；holdout 只在发布前跑。
- 未来任务上的在线指标用简单的序贯检验，提前约定停止条件，避免反复偷看。

## 11. 里程碑

| 阶段 | 内容 | 验收 |
|---|---|---|
| M0（约 1 周） | `turn_snapshots`、迁移 0035、commit + clean 快照、失败不影响轮次 | clean 的 turn 起点能 `worktree add` 回放；dirty/非 git 标不可回放 |
| M1（约 1 周） | `internal/rsi`、`bench.sqlite` 的 `turn_outcomes`、纠正路径摘要、分类器、`ollupi-rsi label/report` | 20 条人工标注与自动标注一致率 > 0.8（或 kappa > 0.6） |
| M2（约 2 周） | `snapshot.Materialize/Diff`、`task_cards`、`ollupi-rsi task/replay`（外部 engine）、checks 判分 | 能从 task card 恢复工作区、跑 engine、跑 checks、记录 exit/score |
| M3（约 2 周） | 从纠正提炼 lesson、从纠正生成 checks 草稿、相似任务检索与交叉验证、带/不带配对回放、三态与状态流转 | 1 条 lesson 在源任务上 improved；任一相似任务 worse 自动淘汰；没有 checks 时拒绝判分 |
| M4（约 2 周） | lesson 写回 memory（人审 + 相似任务门槛）、skill 提案、未来任务度量 | memory 写入可回滚；1 个 skill 被采纳；同类任务纠正率下降或持平且成本不升 |
| M5 | workspace instruction / prompt 提升、文档 | 有可复现的 before/after 报告 |

M0–M3 已落地；M4 的 memory 写回已落地（`lesson -apply/-unapply`），skill 提案与“未来任务度量”未开始。

## 12. 代码落点

| 位置 | 改动 |
|---|---|
| `run/run.go`、`run/end.go` | 通用 `Lifecycle.TurnStarted/TurnEnded`；不知道快照/任务/lesson |
| `host/host.go`、`host/lifecycle.go` | 用 `environment.Boxes.In` 接 `history.Recorder`；`turnEnd` 覆盖 interrupt/timeout |
| `app/turns.go`、`schedule/schedule.go` | `BeforeEnd` 观察外部结束，不拥有 turn |
| `store/store.go`、`store/sqlite/history.go` | `Snapshot` 读写（commit + clean，`ReplaceSnapshot` 修 end） |
| `environment/environment.go` | 已有 `Boxes.In`，不需要改接口 |
| `pkg/sandbox/contract.go` | 已有 `Box.Run` / `Box.Open`，够用 |
| `store/store.go` | `Outcome`/`TaskCard`/`Lesson` 不在这里，在 `bench.sqlite` |
| `store/sqlite/migrations/0035_turn_snapshots.sql` | `turn_snapshots`（运行时 history） |
| `store/sqlite/migrations/0036_snapshot_root.sql` | `turn_snapshot_roots`：这一轮实际运行的目录 |
| `internal/rsi/migrations/` | `turn_outcomes`（M1）、`task_cards`（M2）、`lessons` + `replay_runs` 的 `lesson_id/variant`（M3） |
| `pkg/snapshot/materialize.go` | `Materialize`（`worktree add <commit>`）与 `Diff`（commit..commit） |
| `pkg/snapshot/changes.go` | `Changes`：两个快照之间的逐文件增删行（供 checks 草稿） |
| `workspace/history/` | `Recorder.Take`：用 sandbox 读 commit + `status --porcelain` |
| `internal/rsi/task.go`、`task_store.go` | task card 的裁剪、存取 |
| `internal/rsi/replay.go`、`run_store.go` | 在 initial worktree 里跑外部 engine，记录 `replay_runs`；lesson 追加到 instruction |
| `internal/rsi/lesson.go`、`lesson_store.go` | 从纠正切候选（逐字保留原话 + 改动文件）、`lessons` 存取与状态流转 |
| `internal/rsi/compare.go` | 带/不带配对回放、按 checks 通过率判 `improved/worse/no change` |
| `internal/rsi/similar.go`、`verdict.go` | 相似任务检索；源任务+相似任务汇总和状态流转 |
| `internal/rsi/memory.go` | `ApplyMemory` / `UnapplyMemory`：lesson → memory 的唯一写操作 |
| `internal/rsi/checks.go` | 从纠正生成 checks 草稿（`absent`/`contains`/存在性），不自动落库 |
| `store/sqlite/history.go` | `turn_snapshots` 的实现；内容在仓库里，不另存 |
| `app/turns.go` | 不改；RSI 自己扫描主库，不挂在 turn 流程上 |
| `memory/extract.go` | 不改；lesson 提炼在 `internal/rsi` 里，产出候选后由产品应用 |
| `app/skills.go`、`gateway` | 不改协议；桌面端读 `bench.sqlite`，采纳后调现有 `SetSkill` |
| `prompt/system.go`、`agent/rules.go` | 本阶段不改；prompt 提升走 M5 的开发评审 |
| `gateway/protocol.go` | 不改；bench 不进引擎协议，避免 schema 变更和耦合 |

`conversation/entry.go` 不加新记录种类；快照和标注都在旁路表里，避免改变事件语义和协议。

## 13. 风险与边界

- **快照成本**：大仓库的 untracked 打包可能慢；用上限、跳过、异步。宁可标不可回放，不要拖慢对话。
- **非 git 工作区**：v1 不支持；这是明确的缺口，不是隐藏的失败。
- **标注噪声**：用户不改文件不代表性满意；用 `unknown`，不要硬算 accepted。
- **单用户样本少**：只追大效应；小改动可能永远测不出来。
- **自我欺骗**：agent 不能写检查、不能改参考终态、不能给自己打分；用户的纠正和测试是唯一标准。
- **隐私**：快照含用户代码和可能的数据；只存本机，文件权限 0700，导出要脱敏，保留期可配。
- **注入**：lesson 是数据，不是指令；skill 必须用户采纳；memory 抽取已把输入当 untrusted。
- **回归**：任何 lesson/skill 应用都要有回滚；淘汰机制必须真的运行。
- **存储增长**：快照按 hash 去重 + 90 天保留；lesson 数量设上限。
- **题太简单 / 提示过多**：用 `reproduced` 门禁和过度提示检查；3 次都过的题直接 retire。
- **任务太长 / 多难点混在一起**：一个任务只测一个决策；A 做不对就先拆 B/C/D。
- **verifier 误杀/漏判**：oracle 必须过检查；每 20 条抽一条让用户校准 judge。

## 14. 开放问题

1. 这个用户一周大概有多少个可回放的项目任务？样本量决定能测多大的效应。
2. 是否接受自动应用高置信度的 memory lesson，还是全部走人审？
3. 工作区是否总是 git？如果不是，非 git 的快照要不要做（文件清单 + tar）。
4. 桌面端要不要一个“我学到了什么”的页面，让用户采纳/删除 lesson？
5. 快照保留多久？是否需要加密（SQLCipher 或应用层）？
6. 相似任务检索要不要换成语义/向量检索？现在只有“共同改动文件 + 词重叠”，有些真正的同类题会因为用词不同而漏掉。
