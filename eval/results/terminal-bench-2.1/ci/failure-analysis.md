# Terminal-Bench 2.1 复盘 · 18 道未通过题

> 本文保留第三次运行后的复盘。第四次运行已对其中 9 题进行 [P0 重测](runs/52040020145/README.md)，新增通过 2 题。

[上轮](https://github.com/0xfakeSpike/ollupi/actions/runs/51910409866)未通过的 22 题中，[重测](https://github.com/0xfakeSpike/ollupi/actions/runs/51976013823)有 4 题转为通过。剩余 18 题中，6 题 Agent 非零退出，3 题到达时限，9 题未记录运行异常。另有 2 道 QEMU 题未判分，单独排查。

**先查非零退出原因，给未记录异常的任务增加交付检查。** 对这 18 题逐题比较，两轮间有 3 题通过用例数增加，3 题减少，12 题持平。本轮合计 12/50，上轮 14/50。这个子集是按重测后仍未通过筛出的，不能据此判断模型整体退步或充值效果。

题名链接到重测轨迹，上轮用例数链接到历史轨迹。用例计数来自同一版本题库 `12b7565` 的判分报告。当时的 [CI 汇总器](https://github.com/0xfakeSpike/ollupi/blob/de33975/eval/tb21.py#L55) 只保存用例总数和通过数，既没有失败断言，也没有命令正文或模型响应。下列检查项基于题目要求、判分脚本和工具事件，缺失的证据不作确定归因。

## 1. 6 道非零退出题都没有通过任何用例

其中 5 道连续两轮非零退出。重测中有 4 道在最后一个可见事件结束后，又过了 154–186 秒才退出。对照三次 CI 中的 42 份通过记录，这个间隔的中位数是 6.1 秒，最长 22.4 秒。这里按作答时长减去最后一个事件的结束时刻计算。事件包括工具调用和 Agent 报告，看不到模型流中的数据，也无法据此区分等待、生成和重试。

本地旧试验提供了一条线索。`write-compressor` 的 `turn.error` 明确记录了连续两次截断后无进展，恢复请求上限为 8192 tokens。该次同样只记录了两个工具调用，之后约 196 秒才退出。当时的 [恢复逻辑](https://github.com/0xfakeSpike/ollupi/blob/de33975/run/recovery.go#L85) 会在这种情况下停止。[连接空闲计时器](../../../../pkg/llm/idle.go#L12) 则会在收到数据时重置。两者都可能伴随长时间没有工具事件，**不能用这段间隔认定 180 秒断流或账户欠费**。本地运行与 CI 的版本、环境不同。

| 题目 | 上轮 → 重测用例 | 作答 / 时限（秒） | 证据与优先检查项 |
|---|---:|---:|---|
| [`write-compressor`](runs/51976013823/trials/write-compressor.json) | [0/3](runs/51910409866/trials/write-compressor.json) → 0/3 | 188 / 900 | 两轮各 2 个工具事件，随后分别间隔 183、186 秒。优先记录截断类型及恢复请求是否产生有效工具调用。 |
| [`regex-chess`](runs/51976013823/trials/regex-chess.json) | [0/4](runs/51910409866/trials/regex-chess.json) → 0/4 | 174 / 3600 | 两轮各 3 个工具事件，随后分别间隔 163、170 秒。先看是否生成了可读取的目标文件，再验行为。 |
| [`gpt2-codegolf`](runs/51976013823/trials/gpt2-codegolf.json) | [0/1](runs/51910409866/trials/gpt2-codegolf.json) → 0/1 | 202 / 900 | 上轮超时，本轮约 202 秒后退出，未记录工具事件。先区分首轮请求失败、输出截断和事件未落盘。 |
| [`make-mips-interpreter`](runs/51976013823/trials/make-mips-interpreter.json) | [0/3](runs/51910409866/trials/make-mips-interpreter.json) → 0/3 | 604 / 1800 | 连续两轮非零退出，本轮末段间隔约 178 秒。先用最短程序验证解释器执行，再扩展到首帧输出。 |
| [`path-tracing`](runs/51976013823/trials/path-tracing.json) | [4/5](runs/51910409866/trials/path-tracing.json) → 0/5 | 313 / 1800 | 从 4/5 降到 0/5，末段间隔约 154 秒。先核对目标源码存在、能独立编译，避免最后阶段丢失可用版本。 |
| [`extract-moves-from-video`](runs/51976013823/trials/extract-moves-from-video.json) | [0/2](runs/51910409866/trials/extract-moves-from-video.json) → 0/2 | 1642 / 1800 | 最后一个事件是失败的 agentReport。先定位该事件对应的任务及退出原因，检查能否增量保存已提取结果。 |

## 2. 9 道未记录异常的题，作答时间占时限的中位数为 14.55%

其中 6 题只差一项用例，但一项测试可能覆盖多条核心要求。9 题中有 6 题在最后一次成功的显式写入或编辑后，至少有一个命令返回 0，仍未通过。同期 42 份通过记录中有 37 份也出现过命令失败或非零返回。**验收应针对成果本身**。一次命令成功不能证明交付正确，出现过命令失败也不足以解释最终判分。此统计不解析通过 shell 完成的写入。

| 题目 | 上轮 → 重测用例 | 作答 / 时限（秒） | 证据与优先检查项 |
|---|---:|---:|---|
| [`torch-pipeline-parallelism`](runs/51976013823/trials/torch-pipeline-parallelism.json) | [0/3](runs/51910409866/trials/torch-pipeline-parallelism.json) → 2/3 | 131 / 900 | 末次写入后三次 run_command 均标记 failed，随后只做了两次 glob。先检查依赖和最小单进程前后向，再对照双进程结果。 |
| [`mteb-retrieve`](runs/51976013823/trials/mteb-retrieve.json) | [1/2](runs/51910409866/trials/mteb-retrieve.json) → 1/2 | 57 / 1800 | 两轮均 1/2。按判分脚本可推断结果文件存在，单行内容校验未过。复算检索排名、核对模型版本和文档索引。 |
| [`mteb-leaderboard`](runs/51976013823/trials/mteb-leaderboard.json) | [1/2](runs/51910409866/trials/mteb-leaderboard.json) → 1/2 | 190 / 3600 | 两轮均 1/2。复核榜单日期、全任务覆盖要求、排序列和最终单行模型名。 |
| [`gcode-to-text`](runs/51976013823/trials/gcode-to-text.json) | [0/2](runs/51910409866/trials/gcode-to-text.json) → 1/2 | 377 / 900 | 文件存在性与内容各一项，可推断内容未过。末次写入后无命令事件。用独立渲染核对字符和方向。 |
| [`build-pov-ray`](runs/51976013823/trials/build-pov-ray.json) | [0/3](runs/51910409866/trials/build-pov-ray.json) → 2/3 | 623 / 12000 | 只用约 5% 时限。分别核对版本、源码完整性和场景渲染，当前无法从 2/3 唯一定位失败项。 |
| [`raman-fitting`](runs/51976013823/trials/raman-fitting.json) | [1/3](runs/51910409866/trials/raman-fitting.json) → 1/3 | 323 / 900 | 连续三次 CI 均 1/3。文件存在，两组峰参数检查均未通过。核对 JSON 结构、基线、峰宽定义和拟合残差。 |
| [`path-tracing-reverse`](runs/51976013823/trials/path-tracing-reverse.json) | [2/3](runs/51910409866/trials/path-tracing-reverse.json) → 0/3 | 164 / 1800 | 上轮 2/3，本轮 0/3。文件存在性检查也未通过。先验输出路径和静态编译，再做相似度检查。 |
| [`filter-js-from-html`](runs/51976013823/trials/filter-js-from-html.json) | [0/2](runs/51910409866/trials/filter-js-from-html.json) → 0/2 | 378 / 1800 | 本轮 22 个命令均返回 0，两个用例均未过。分别验证过滤效果和正常 HTML 保持不变，检查验证环境是否就绪。 |
| [`chess-best-move`](runs/51976013823/trials/chess-best-move.json) | [0/1](runs/51910409866/trials/chess-best-move.json) → 0/1 | 501 / 900 | 两轮均 0/1。单项测试不能区分文件缺失、格式或棋步错误。分开核对棋盘识别、候选合法性、并列解和最终文件。 |

## 3. 3 道触及时限的题需要不同的时间策略

仅 `make-doom-for-mips` 连续两轮超时。建议让 [Harbor 适配层](../../../harbor/ollupi_agent.py) 把本题的实际时限传给评测进程，并在工具返回时更新剩余预算。优先保留能运行的产物，在剩余时间不足以完成新一轮长任务时转入验收。实验沿用原题时限。

| 题目 | 上轮 → 重测用例 | 作答 / 时限（秒） | 证据与优先检查项 |
|---|---:|---:|---|
| [`make-doom-for-mips`](runs/51976013823/trials/make-doom-for-mips.json) | [0/3](runs/51910409866/trials/make-doom-for-mips.json) → 0/3 | 900 / 900 | 本轮有 33 次成功写入或编辑，最后一次编辑后没有运行命令。先打通编译、启动和第一帧，再逐步修改。 |
| [`mcmc-sampling-stan`](runs/51976013823/trials/mcmc-sampling-stan.json) | [4/6](runs/51910409866/trials/mcmc-sampling-stan.json) → 4/6 | 1800 / 1800 | 两轮都是 4/6。最后一个命令在约 1551 秒启动，记录停在 inProgress。先验证依赖与小规模采样，再给正式执行和结果导出分配预算。 |
| [`train-fasttext`](runs/51976013823/trials/train-fasttext.json) | [1/2](runs/51910409866/trials/train-fasttext.json) → 0/2 | 3601 / 3600 | 上轮 1/2，本轮超时。最后一条命令没有同步退出码。先保存能加载的模型，跟踪后台任务完成情况，检查模型体积与留出集表现。 |

## 4. 两道未判分题先验证判分器

[`qemu-alpine-ssh`](runs/51976013823/trials/qemu-alpine-ssh.json) 与 [`qemu-startup`](runs/51976013823/trials/qemu-startup.json) 重测分别有 17 和 6 个事件，均无 Agent 异常记录，测试数均为 0。本地旧批次两道题的 `verifier/test-stdout.txt` 都出现 Debian 依赖下载 404，随后找不到 curl 和 uvx，pytest 没能启动。CI 暂无对应错误详情。先用同版镜像跑参考解验证能否产出非空测试报告，再决定是否重测 Agent。参考解运行不计入 Ollupi 成绩。

## 5. 下一轮实验

1. **先补诊断。** 从 [评测进程](../../../main.go#L293) 读取结束状态、输出用量，并把截断、连接空闲、上游明确报告的限额错误和其他错误归为固定类别。从 [模型代理](../../../tbproxy/main.go) 记录请求状态码、首字节耗时和重试次数。在汇总器区分判分报告缺失、空报告与正常判分，保留失败用例的安全标识。公开产物只写白名单字段，不上传原始错误文本、请求、命令或模型内容。
2. **分别验证两项改动。** 对 `write-compressor`、`regex-chess` 先确认是否截断。若确认，比较现有恢复策略与缩小首步交付、分段写入的效果，记录首次有效写入时间、截断次数和最终判分。对 `torch-pipeline-parallelism`、`mteb-retrieve`、`gcode-to-text` 单独试验收尾检查，要求按题面验证交付物，并在检查失败时留一次修复机会。检查只使用题面与任务环境，不把隐藏测试或答案交给 Agent。
3. **固定比较条件。** 保持模型、题库、时限和并发一致，每项改动只改变一个因素，对照组与实验组交替运行。每题每组先跑 3 次，附上每次原始判分和用量，按全部尝试计算通过比例。样本只用于筛选改动，另选未参与调优的题验证回归。
