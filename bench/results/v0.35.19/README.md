# Ollupi v0.35.19 native benchmarks

Measurements from 5 December 2026 on an 8-core Apple M1 with 16 GiB of RAM, macOS 27.2.1 and Go 1.27.0. Each experiment ran once against clean revision [13630c1](https://github.com/0xfakeSpike/ollupi/commit/13630c137a601cb8788a3ad81bf0b3e46a0c8509). The suite uses simulated model calls and tools. Every log records its command, local start time (Asia/Shanghai), commit and machine.

This snapshot contains 24 native workloads and three CSV timelines. The remaining experiments are the shard sweep and the two connection tests. The earlier native results and third-party comparison were measured on v0.18.0 with an 8 GiB M1.

| Workload | Result |
|---|---|
| Six concurrency levels from 512 to 4,096 sessions | 36,864 turns, zero failures |
| 4,096 sessions | 94.0 turns/s, p50 40.7 s, p99 48.0 s, peak RSS 897 MiB |
| 3,000 turns at a provider quota of 256 | 182.3 s, zero failures and zero HTTP 429s |
| 50,000 parked sessions | 68.3 MiB RSS and 393.8 MiB on disk |
| 30 process kills | 600/600 turns completed, zero duplicate tool executions and 100/100 background reports |

![Median turn duration and peak RSS across six concurrency levels](../../../docs/images/bench-capacity-v0.35.19.svg)
