# Terminal-Bench 4.1.0 失败分析

[GitHub Actions 运行 51929695918](https://github.com/0xfakeSpike/ollupi/actions/runs/51929695918)使用 `de33975` 和 `qwen4-35b-a3b`，清单内 49 题各跑一次。[原始汇总](README.md)中 2 题通过、45 题未通过、2 题未判分。以下统计只针对这批样本。

**先查异常退出，再查交付和验证。** 20 题异常退出，其中 11 题最后一次可见动作结束后又过了两分钟以上才退出。另外 25 题没有记录异常，23 题至少通过一项检查。即使把 20 题异常退出全部解决，仍需单独处理这 25 题。两题未判分在进入作答前就有兼容性问题的迹象。

## 退出前发生了什么

| 观察项 | 非零退出且未通过 | 未记录异常且未通过 |
|---|---:|---:|
| 题数 | 20 | 25 |
| 通过 0 项 | 11 | 2 |
| 未见成功的显式文件写入或编辑 | 9 | 1 |
| 可见事件数中位数 | 29 | 58 |
| 成功写入或编辑次数中位数 | 1 | 14 |
| 末次事件结束到作答结束的中位时间 | 139.17 秒（19 题可算） | 10.68 秒（25 题可算） |
| 上述间隔超过 120 秒 | 11 | 0 |

- **长间隔集中在异常组。** `biped-contact-dynamics` 在前 4 秒左右做了 5 次操作，随后 187.74 秒没有新事件。`session-window-debug` 前 8 秒出现 10 次操作，随后空了 178.49 秒。另一端是 `mp-checkpoint-consolidation`，仅 1.2 秒就退出，没有事件，验证器仍给出 0/4。后者应先查进程启动和首次请求。
- **不能把非零退出统一归因于欠费或截断。** [评测程序](../../main.go)在回合未完成时也会以非零码结束。[旧版汇总](https://github.com/0xfakeSpike/ollupi/blob/de33975/eval/tb21.py)只保留工具事件和 agentReport，缺少请求状态、结束原因、重试和具体报错。间隔可能包含模型生成、等待、重试或收尾，120 秒只是用来分组的观察阈值。
- **并发影响没有定论。** 对齐本次与 2.1 的 [50 题](https://github.com/0xfakeSpike/ollupi/actions/runs/51910409866)及 [24 题](https://github.com/0xfakeSpike/ollupi/actions/runs/51976013823)的 `Run one Harbor trial` 步骤起止时间，47 道已判分题中，有重叠的 41 题里 17 题异常退出，无重叠的 6 题里 3 题异常退出。步骤重叠不代表同时请求模型，无重叠样本也很少。
- **没有耗尽整题时限的记录。** 原题 28,800 秒，[4.1 脚本](../../tb41.py)按一半给 14,400 秒。45 题失败的中位用时 561.66 秒，37 题不到时限的 10%，最长的 `retro-console-soc` 用了 2,946.44 秒。仍需区分单条命令被终止与整题超时。5 题共 6 条命令返回 137，其中 4 条历时约 30 秒。仅凭退出码无法区分命令时限、内存压力或其他终止原因。

## 无异常的失败要看交付物和判分逻辑

25 题中有 20 题在最后一次显式编辑后跑过至少一条退出码为 0 的命令。摘要不含命令内容，无法判断它是否验证了最终产物。以下按本地固定版本 4.1.0 的各题 `tests/` 脚本核对，区分可以定位的阶段和待查假设。

| 题目 | 能定位到的事实 | 下一步优先查 |
|---|---|---|
| `fin-saccr-rwa` 0/24 | `checks.py` 中 CSV 和工作簿存在性各占一项，两项均未通过。未见显式编辑，6 次命令中有 2 次工具调用失败 | 检查最终文件是否落在要求路径、能否被独立验证环境看到 |
| `cargo-flight-dispatch` 0/40 | 有 13 次成功编辑。大量用例依赖同一个计划及其派生数据，另有重新执行规划程序的检查 | 先定位共享输入、输出读取或程序重跑时的首个错误，暂不能认定是 40 个独立逻辑问题 |
| `coq-block-bound` 2/3 | `test.sh` 使用 pytest -x，`test_state.py` 有 4 项。按默认顺序推断，编译和类型通过，第三项公理依赖检查很可能失败 | 保留首条失败检查名，确认是验证编译错误还是证明依赖不满足条件。第 4 项可能未运行 |
| `wal-recovery-ordering` 95/97 | `test.sh` 先过 3 项门槛，再做最多 10 轮行为测试，失败即停。汇总只读最后复制的那一轮，所以已进入行为验证阶段 | 记录失败轮次和检查名，区分稳定错误和偶发错误 |
| `layout-config-recreation2` 8/9 | 52 次成功编辑，末次写入后没有命令。检查包括结构、渲染和像素相似度 | 核对最终版本，现有数据无法断言是哪一项失败 |
| `foodstuff-beta-activity` 9/13 | 最后编辑后仅一次命令调用，工具标记为失败，约 5 秒后结束 | 检查最终验证失败后是否还有修复机会 |
| `react-lead-form` 58/167 | 38 次成功编辑，35 次命令中 32 次返回 0，仍有 109 项未通过 | 按交互流程归类失败，找共同前置条件，避免把命令成功当成验收完成 |

### 两个容易误判的分数

- [photonic-waveguide-routing](trials/photonic-waveguide-routing.json) **12/14**，实际只记录到一次读文件，随后异常退出。`tests/checks.py` 中 12 项用合成数据验证几何检查器，仅 2 项调用提交结果进行合法性和最优性检查。缺少有效提交也可能得到 12/14。
- [vba-userform-port](trials/vba-userform-port.json) **1/1 仍未通过**。`tests/test_scoring.py` 只有一个外层测试，它执行完就可以通过。独立的 reward 要求 29 条工作流全部成功，应用启动失败也会得到 0。当前缺少 `trace_summary.json`，不知道有几条流程失败。

因此，357/888 只反映各验证器上报的检查计数，无法用它衡量任务完成度或直接排序重测优先级。

## 两题未判分

1. [cumulative-layout-shift](trials/cumulative-layout-shift.json) 的 `ValueError` **可在本地复现**。使用 CI 同版 Harbor 0.25.0 加载该题 `task.toml` 和 [Ollupi 适配器](../../harbor/tb21_agent.py)，执行能力校验。该题声明了 `skills_dir`，适配器的 `capabilities.skills` 为假，Harbor 在启动前拒绝了该配置。对照题 `nextjs-performance` 通过同一校验。建议先实现并验证技能加载，再声明支持。复现范围仅限配置校验。
2. [risk-scorer-replay](trials/risk-scorer-replay.json) 的 `NonZeroAgentExitCodeError` **疑似来自沙箱预检**。无作答时长、事件或判分。题目 Dockerfile 默认以 `nobody` 在 root 所有的 `/app` 下运行，允许写入 `parityctl` 和 `output` 子目录。[适配器](../../harbor/ollupi_agent.py)启动前调用 [checkSandbox](../../main.go)，要求当前目录自身可写。应先记录预检阶段、实际用户和目录权限，验证是否误拒绝了有可写子目录的合法环境。原 CI 缺少 stderr，仍需确认。

## 优先级与验证办法

1. **P0 先把 2.1 的请求诊断接入 4.1。** 本次用旧版引擎，上下文设为 131,072，未显式设置输出上限，实际请求值未知。检查 `2980e89` 发现 [tb41.py](../../tb41.py) 复用代理但没有调用 [tb21.configure_model](../../tb21.py)，因此 2.1 的请求指标和该模型的 1,000,000 上下文、32,768 输出配置没有随之启用。汇总还受 2.1 题单限制。公共截断恢复逻辑可随新引擎生效，但直接重跑仍缺少定位依据。建议按数据集传入题源路径，记录每次请求的状态类别、耗时、重试、token 用量、结束原因和恢复结果。区分启动、模型、命令、校验各阶段，不上传请求正文、密钥或原始输出。
2. **P0 单独验证两题启动兼容性。** 在发起付费请求前完成能力和工作目录检查，保留失败阶段。已判分但 1.2 秒退出的题也应采集首次请求是否发出的标记。
3. **P1 补交付前验证和判分摘要。** 从题面提取交付路径和验收条件，最终编辑后检查文件存在、可读、格式与关键行为。单条命令失败时记录超时或信号信息。评测结束后单独汇总允许公开的失败检查标识、失败轮次、工作流计数和 reward，避免将隐藏用例内容反馈给作答模型。
4. **小规模对照后再扩大重测。** 先选 `session-window-debug`、`ks-solver-cpp` 观察长间隔，`mp-checkpoint-consolidation` 观察启动，`telecom-entity-resolution` 观察末次编辑后异常退出，`wal-recovery-ordering` 和 `vba-userform-port` 验证判分摘要。先固定模型和预算验证诊断，再单独改变输出预算，比较非零退出、截断恢复、有效判分和整题通过情况。该建议尚未触发重跑。

## 45 题逐题证据

数据来自 [results.json](results.json) 及逐题轨迹。事件包含工具和 agentReport。编辑只计状态为 completed 的 write_file 和 edit_file，命令也可能写文件。末改后成功命令只计最后一次显式编辑之后返回 0 的 run_command。末段按作答秒数减去最后一个可见事件结束时间计算。表内时间单位均为秒，横线表示无从计算。

### 异常退出（20 题）

| 题目 | 用例 | 用时 | 事件 | 编辑 | 末改后成功命令 | 末段 | 观察或排查方向 |
|---|---:|---:|---:|---:|---:|---:|---|
| [ks-solver-cpp](trials/ks-solver-cpp.json) | 0/2 | 286.61 | 1 | 0 | — | 200.33 | 长间隔，未见显式编辑 |
| [biped-contact-dynamics](trials/biped-contact-dynamics.json) | 0/3 | 191.67 | 5 | 0 | — | 187.74 | 长间隔，未见显式编辑 |
| [vf2-speedup-networkx](trials/vf2-speedup-networkx.json) | 0/60 | 382.87 | 10 | 1 | 4 | 181.38 | 长间隔，查末次模型请求 |
| [session-window-debug](trials/session-window-debug.json) | 4/9 | 185.93 | 10 | 0 | — | 178.49 | 长间隔，未见显式编辑 |
| [hof-topology-interpenetration](trials/hof-topology-interpenetration.json) | 0/38 | 456.99 | 17 | 4 | 1 | 171.6 | 长间隔，查末次模型请求 |
| [photonic-waveguide-routing](trials/photonic-waveguide-routing.json) | 12/14 | 163.61 | 1 | 0 | — | 161.94 | 仅一次读文件，12 项为自测 |
| [production-planning](trials/production-planning.json) | 1/20 | 210.4 | 16 | 1 | 7 | 161.71 | 长间隔，查末次模型请求 |
| [kv-live-surgery](trials/kv-live-surgery.json) | 0/6 | 539.96 | 42 | 0 | — | 142.52 | 长间隔，曾返回 137 |
| [freight-dispatch-shift](trials/freight-dispatch-shift.json) | 0/9 | 165.71 | 14 | 0 | — | 140.61 | 长间隔，未见显式编辑 |
| [rs-archive-clone](trials/rs-archive-clone.json) | 0/57 | 941.46 | 53 | 13 | 1 | 139.17 | 长间隔，查末次模型请求 |
| [heat-pump-warranty](trials/heat-pump-warranty.json) | 1/21 | 441.53 | 61 | 7 | 4 | 126.67 | 长间隔，查末次模型请求 |
| [freecad-spring-clip](trials/freecad-spring-clip.json) | 0/2 | 347.51 | 11 | 0 | — | 93.2 | 曾有后台报告返回 126，查执行权限 |
| [gsea-proteomics](trials/gsea-proteomics.json) | 0/16 | 1662.78 | 126 | 12 | 6 | 81.06 | 查回合终止原因及末次请求 |
| [freecad-platform-drawing](trials/freecad-platform-drawing.json) | 0/3 | 1205.98 | 112 | 27 | 2 | 70.64 | 两条命令返回 127 |
| [legacy-utility-triage](trials/legacy-utility-triage.json) | 1/20 | 1228.3 | 60 | 3 | 32 | 66.95 | 查回合终止原因及末次请求 |
| [layout-config-recreation](trials/layout-config-recreation.json) | 1/12 | 830.87 | 70 | 28 | 0 | 59.99 | 最后一次编辑后没有命令 |
| [telecom-entity-resolution](trials/telecom-entity-resolution.json) | 9/10 | 1527.13 | 93 | 40 | 0 | 40.54 | 末次编辑后退出，核对最终版本及失败项 |
| [vllm-deepseek-streaming](trials/vllm-deepseek-streaming.json) | 3/7 | 176.84 | 41 | 0 | — | 12.61 | 曾返回 127，查工具是否可用 |
| [sglang-qwen-burst](trials/sglang-qwen-burst.json) | 3/13 | 1137.7 | 139 | 18 | 1 | 7.69 | 10 次 edit_file 失败，查编辑失败后的恢复 |
| [mp-checkpoint-consolidation](trials/mp-checkpoint-consolidation.json) | 0/4 | 1.2 | 0 | 0 | — | — | 无事件，查启动和首次请求 |

### 未记录异常（25 题）

| 题目 | 用例 | 用时 | 事件 | 编辑 | 末改后成功命令 | 末段 | 观察或排查方向 |
|---|---:|---:|---:|---:|---:|---:|---|
| [batched-eval-parity](trials/batched-eval-parity.json) | 1/5 | 841.17 | 67 | 20 | 3 | 11.49 | 两条命令返回 127 |
| [bun-sourcemap-leak](trials/bun-sourcemap-leak.json) | 27/37 | 497.7 | 58 | 16 | 1 | 14.05 | 查未通过的检查标识 |
| [cad-model](trials/cad-model.json) | 2/8 | 614.61 | 83 | 20 | 1 | 7.52 | 4 次命令调用失败，核对失败项 |
| [cargo-flight-dispatch](trials/cargo-flight-dispatch.json) | 0/40 | 603.62 | 45 | 13 | 3 | 17.94 | 查共享的计划文件和程序重跑 |
| [coq-block-bound](trials/coq-block-bound.json) | 2/3 | 250.77 | 6 | 3 | 0 | 9.39 | 疑似第三项公理依赖检查 |
| [ctr-optimization](trials/ctr-optimization.json) | 3/4 | 561.66 | 35 | 10 | 4 | 9.1 | 查未通过的检查标识 |
| [data-anonymization](trials/data-anonymization.json) | 6/8 | 2366.39 | 116 | 26 | 2 | 10.68 | 5 次命令调用失败，另有返回 127 |
| [fin-saccr-rwa](trials/fin-saccr-rwa.json) | 0/24 | 103.53 | 14 | 0 | — | 71.01 | 两项文件存在性检查均未通过 |
| [foodstuff-beta-activity](trials/foodstuff-beta-activity.json) | 9/13 | 126.2 | 22 | 6 | 0 | 5.07 | 最后一次命令调用失败 |
| [freecad-impeller](trials/freecad-impeller.json) | 1/2 | 592.15 | 40 | 9 | 4 | 6.43 | 4 次命令调用失败，核对失败项 |
| [glycan-ms2-elucidation](trials/glycan-ms2-elucidation.json) | 11/12 | 263.39 | 31 | 9 | 5 | 9.25 | 2 次命令调用失败，核对失败项 |
| [html-js-filter](trials/html-js-filter.json) | 1/2 | 296.23 | 32 | 11 | 2 | 7.14 | 2 次命令调用失败，核对失败项 |
| [intrastat-meldung](trials/intrastat-meldung.json) | 40/47 | 864.24 | 58 | 9 | 3 | 12.26 | 46/47 条命令返回 0，查最终交付校验 |
| [layout-config-recreation2](trials/layout-config-recreation2.json) | 8/9 | 1772.17 | 154 | 52 | 0 | 5.58 | 末次写入未再执行命令，曾返回 137 |
| [mvcc-lsm-compaction](trials/mvcc-lsm-compaction.json) | 11/15 | 875.89 | 48 | 7 | 2 | 11.14 | 查回归用例、可见性和存储约束 |
| [nextjs-performance](trials/nextjs-performance.json) | 3/7 | 792.02 | 98 | 30 | 2 | 13.76 | 1 次命令调用失败，核对失败项 |
| [ontology-kg-querying](trials/ontology-kg-querying.json) | 8/13 | 1529.26 | 110 | 21 | 3 | 9.09 | 4 次命令调用失败，核对失败项 |
| [pretrain-shard-corruption](trials/pretrain-shard-corruption.json) | 7/12 | 2010.68 | 148 | 24 | 1 | 87.68 | 曾返回 137，查子进程终止原因 |
| [protein-autointerp-disulfide](trials/protein-autointerp-disulfide.json) | 1/2 | 387.87 | 13 | 3 | 2 | 7.77 | 查未通过的检查标识 |
| [react-lead-form](trials/react-lead-form.json) | 58/167 | 809.24 | 89 | 38 | 2 | 16.46 | 查交互流程的共同失败点 |
| [retro-console-soc](trials/retro-console-soc.json) | 4/8 | 2946.44 | 83 | 31 | 3 | 28.76 | 两次命令返回 137 |
| [roy-polymorph-cn](trials/roy-polymorph-cn.json) | 2/3 | 415.73 | 30 | 10 | 2 | 6.08 | 曾返回 127，查命令依赖 |
| [sound-change-cascade](trials/sound-change-cascade.json) | 5/7 | 966.7 | 65 | 24 | 0 | 9.1 | 曾返回 137，最后写入后无命令 |
| [vba-userform-port](trials/vba-userform-port.json) | 1/1 | 1557.04 | 143 | 45 | 2 | 14.76 | 查 29 条工作流的实际通过数 |
| [wal-recovery-ordering](trials/wal-recovery-ordering.json) | 95/97 | 331.51 | 50 | 14 | 4 | 11.47 | 查行为测试失败轮次 |
