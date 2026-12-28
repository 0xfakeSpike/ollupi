# 调度压测 · 2026-12-28

[源码 fc82499](https://github.com/ollupi/ollupi/commit/fc82499da50e036ae22fe8bedcedecf0d7669eae) · [调度算法](https://ollupi.app/zh/engine/scheduling) · [混合负载日志](steady.log) · [多用户运行计数](runs.csv) · [多用户分组数据](cohorts.csv)

Apple M6，32 GiB，macOS 27.2.1，Go 1.27.5 arm64。每档独立建库，串行执行一次。调用本机 Host、SQLite、Feed 和 HTTP 模型客户端，模型与工具使用模拟延迟。机器同时有其他活动，部分档位期间有编译任务。结果仅描述本次采样，未覆盖网关或真实推理。

## 指标

- 混合负载固定 32 个 Agent 槽、32 路模型并发和 100 个工具槽。单用户每会话连续两轮，每轮 3 次模型请求（250 ± 20 毫秒）和 2 次前台工具调用（各 100 毫秒）。
- 多用户场景中，4 名重用户先提交 3 秒，随后加入 8 名普通用户，每人 4 个会话。各会话收到完成事件后立即发下一轮。共同提交 8 秒后停止并排空。模型延迟为 150 ± 20 毫秒。
- 独立额度下，每名重用户有 8 路，每名普通用户有 4 路。共享额度下，所有人使用同一客户端的 64 路。每轮只发一次模型请求。
- 工具场景中，每名重用户有 12 个会话和 4 路模型额度。每名普通用户也有独立的 4 路额度。16 个工具槽由所有用户共享，本次仅发出前台调用，每人最多占 12 个。每轮长工具耗时 4 秒，短工具耗时 50 毫秒，工具调用前后各请求一次模型。
- `heavy` 为重用户，`chat` 为纯对话用户，`short` 为 4 名短工具用户。`turns` 包含预热和排空，`completed_8s` 只统计共同提交期间结束的轮次。延迟统计覆盖全部轮次。`wait` 从提交前计至模拟服务收到首次请求，`turn` 计至轮次结束。两者均以毫秒计。

## 复现

从仓库根目录用 Bash 运行。[多用户驱动](users.go.txt)只替换临时副本中的 `bench/users.go`。[汇总脚本](summarize.py)校验轮次、时间戳、并发峰值、失败和 HTTP 429 计数。重跑的原始记录保留在临时目录。

```bash
set -eo pipefail
results="$PWD/bench/results/scheduling-2026-12-28"
work=$(mktemp -d)
echo "$work"
git archive fc82499 | tar xf - -C "$work"
cd "$work"
go build -tags sqlite_fts5 -o stock ./bench
cp "$results/users.go.txt" bench/users.go
go build -tags sqlite_fts5 -o mixed ./bench
for n in 32 64 128 256 512; do
  ./stock steady -c "$n" -turns 2 -slots 32 -calls 32 -latency 250ms -jitter 20ms -tool 100ms -rounds 2
done
./mixed users -h 4 -n 512 -hc 8 > 1.json
./mixed users -h 4 -n 768 -hc 8 > 2.json
./mixed users -h 4 -n 512 -shared 64 > 3.json
./mixed users -h 4 -n 768 -shared 64 > 4.json
./mixed users -h 4 -n 12 -hc 4 -long 4s -slots 16 -cap 12 > 5.json
python3 "$results/summarize.py" {1..5}.json
```
