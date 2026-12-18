# Ollupi v0.35.19 native benchmarks

On 5 December 2026, all 27 supported experiments in the [Go runner](../../run.sh) ran serially against [`13630c1`](https://github.com/0xfakeSpike/ollupi/commit/13630c137a601cb8788a3ad81bf0b3e46a0c8509). Each text file gives the command, start time (Asia/Shanghai), revision and machine. The CSV files contain the burst timeline and the 30-second samples from both eight-minute runs.

The host was an 8-core Apple M1 with 16 GiB RAM, macOS 27.2.1 and Go 1.27.0. The [v0.18.0 baseline](../) ran on an 8-core M1 with 8 GiB RAM. Each column represents one run per load on its respective machine. The former workspace-write command benchmark has no equivalent in this build. The [four-harness comparison](../../../bench/compare/README.md) was measured separately on v0.18.0.

## Concurrent sessions

![Median turn duration and peak RSS](../../../docs/images/bench-capacity-v0.35.19.svg)

Each session immediately starts the next of three turns when its previous turn ends. Slots and provider concurrency equal the session count. The simulated turn takes a nominal 17 s (three model calls at 5 s ± 2 s and two 1 s tools).

| Sessions | p50 (s) | v0.18.0 p50 (s) | p99 (s) | Turns/s | CPU cores | Peak RSS (MiB) | Failed turns |
| --- | --- | --- | --- | --- | --- | --- | --- |
| [512](steady-512.txt) | 17.2 | 17.4 | 21.6 | 24.6 | 1.01 | 185 | 0 |
| [1024](steady-1024.txt) | 17.5 | 18.4 | 22.0 | 49.3 | 2.18 | 314 | 0 |
| [1536](steady-1536.txt) | 17.8 | 17.8 | 22.9 | 71.9 | 3.18 | 444 | 0 |
| [2048](steady-2048.txt) | 22.5 | 21.5 | 28.0 | 80.1 | 3.45 | 533 | 0 |
| [3072](steady-3072.txt) | 30.2 | 32.0 | 36.4 | 91.6 | 3.83 | 716 | 0 |
| [4096](steady-4096.txt) | 40.7 | 48.2 | 48.0 | 94.0 | 3.97 | 897 | 0 |

The `db_*` callbacks and `conn_wait_*` fields in these files sample the store’s writer handle. They exclude waits for the separate four-connection read pool and the time spent in the application’s write queue. Root-cause attribution requires separate instrumentation. [Benchmark counters](../../dbstats.go) · [Store](../../../store/sqlite/sqlite.go)

## Memory and burst traffic

- With 50000 sessions waiting for user input, the engine held 68.3 MiB RSS and used 393.8 MiB on disk. The 48 turns run alongside those sessions had a median duration of 5048 ms. In the one-process-per-session control, mean RSS across 20 processes was 41.5 MiB per process. [Parked](parked.txt) · [Isolated](isolated.txt)
- The 3000-turn burst took 182.3 s against a quota floor of 175.8 s. Peak in-flight calls reached 256 with 0 HTTP 429 responses and 0 failed turns including probes. [Burst](burst.txt) · [Timeline](burst.csv)

## Background work and recovery

- With 256 long commands on 32 slots, a new session’s median wait for its first model call was 16 ms in background mode and 144.488 s in foreground mode. Probe turn p50 was 5.1 s and 149.6 s respectively. [Background](background.txt) · [Foreground](background-foreground.txt)
- After 30 process kills the harness recorded 600 completed turns, 0 open turns, 0 duplicate tool executions and 100/100 background reports. Restart p50 was 29 ms. With a 1.5 s lease and a standby, 8 kills yielded 480 completed turns and a median restart time of 1427 ms. [Crash](crash.txt) · [Standby](crash-lease.txt)
- With 10, 100 and 1,000 turns of history, median time to the first request was 5.6, 11.5, 81.4 ms respectively. Restarting with 10000 waiting and 500 active sessions took 2 ms to start and 400 ms from restart to reissue the active requests. [Resume](resume.txt)

## User fairness

A heavy user runs 1,024 sessions alongside 32 users with eight sessions each. The last experiment deliberately sets the heavy user's call concurrency above its provider quota.

| Workload | Slots/user (0 = unlimited) | Other users’ wait p50 (ms) | Other users’ turn p50 (s) | Others’ 429s | Others’ failed turns | Heavy user’s 429s | Heavy user’s failed turns |
| --- | --- | --- | --- | --- | --- | --- | --- |
| [users](users.txt) | 0 | 254346 | 271.7 | 0 | 0 | 0 | 0 |
| [users-slots](users-slots.txt) | 64 | 8 | 17.1 | 0 | 0 | 0 | 0 |
| [users-limit](users-limit.txt) | 64 | 8 | 17.1 | 0 | 0 | 7303 | 143 |

## Shards

All shard processes, the provider, router and driver share the test machine. Each step runs 4,096 sessions over **64 client WebSockets**. Each of the 64 users shares one socket across 64 sessions. The driver sends `thread/start` and `turn/start` requests and reads `turn/changed` notifications. Three turns per session give 12,288 turns per step. Models and tools are simulated. These rates describe completed turns, not network bandwidth. [Raw shard log](shards.txt)

| Shards | Route | Turns/s | p50 (s) | p99 (s) | CPU cores, all processes | Failed turns |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | shard | 95.1 | 35.5 | 51.0 | 4.50 | 0 |
| 1 | router | 93.5 | 35.8 | 50.2 | 4.47 | 0 |
| 2 | router | 108.6 | 31.5 | 44.3 | 5.50 | 0 |
| 4 | router | 120.1 | 27.7 | 37.6 | 5.71 | 0 |

## Provider faults, tools and scheduled work

- With 5% injected model errors and other traffic competing for quota, p99 was 26.7 s and 0 turns failed. With log-normal model latency at 1,536 sessions, p99 was 43.2 s and 0 turns failed. [Faults](steady-faults.txt) · [Long tail](steady-lognormal.txt)
- With 1,024 sessions running `sleep 1` through the local full-access benchmark fixture, turn p50 was 24.9 s, p99 was 30.8 s and 0 turns failed. [Command fixture](steady-full-access.txt)
- In mixed load the 1000 scheduled jobs drained in 57.3 s, with 0 failed turns. The fan-out run ended 576 turns from 64 parents and 512 subagents in 325.3 s with 0 failed turns. [Mixed load](mix.txt) · [Fan-out](fanout.txt)

## Eight-minute runs

256 sessions ran with 1 s model calls and 0.2 s tool calls. The counts below sum turns ended within the sampling windows. In-flight turns can finish after the last sample.

| History policy | Sampled turns ended | Mean history (first → last sample) | Window p50 (first → last, s) | Observed RSS range (MiB) |
| --- | --- | --- | --- | --- |
| [Replace after 10 turns](soak.csv) | 35001 | 9 → 7 | 3.48 → 3.50 | 150–174 |
| [Keep full history](soak-history.csv) | 16901 | 9 → 67 | 3.49 → 11.99 | 148–291 |

## Connections

One user per idle WebSocket. The final step restarts the shard. The driver counts reconnect events until it reaches the target or times out. One client can contribute more than one event. The raw output records initial and retry failures for each step, memory usage, file descriptors and CPU. [Direct](conns.txt) · [Router](conns-router.txt)

| Route | Target | Connected | Connect time (s) | Shard RSS (MiB) | Router RSS (MiB) | Final outcome |
| --- | --- | --- | --- | --- | --- | --- |
| [conns](conns.txt) | 1000 | 1000 | 5.3 | 103.1 | — | — |
| [conns](conns.txt) | 2000 | 2000 | 5.3 | 176.9 | — | — |
| [conns](conns.txt) | 4000 | 4000 | 10.6 | 305.9 | — | — |
| [conns](conns.txt) | 8000 | 8000 | 21.2 | 534.1 | — | 8000 reconnect events in 78.2 s (all_back=true) |
| [conns-router](conns-router.txt) | 1000 | 1000 | 5.6 | 101.2 | 115.4 | — |
| [conns-router](conns-router.txt) | 2000 | 2000 | 5.3 | 167.1 | 164.4 | — |
| [conns-router](conns-router.txt) | 4000 | 4000 | 10.7 | 295.0 | 326.3 | 4000 reconnect events in 41.6 s (all_back=true) |


During the routed restart, Go logged attempts to write an HTTP response on an already hijacked connection. The driver reached its target of 4,000 reconnect events. It also recorded 9,626 refused attempts and 7,513 other failed attempts during the storm.

## Reproduce this snapshot

Run the following commands one after the other. For this snapshot, each command started in a clean checkout of the measured revision. The versioned directory holds the published snapshot. The runner writes local runs into `bench/results/`. These explicit IDs also work with the original tagged runner, whose no-argument list still includes the retired workspace-write mode.

```sh
bench/run.sh steady-512 steady-1024 steady-1536 steady-2048 steady-3072 steady-4096 soak-history
bench/run.sh burst crash crash-lease parked isolated resume steady-faults steady-lognormal steady-full-access background background-foreground mix fanout soak users users-slots users-limit
bench/run.sh shards conns conns-router
```
