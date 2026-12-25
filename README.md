<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/ollupi/ollupi-docs/main/docs/public/logo/logo-dark.svg">
    <img alt="Ollupi" src="https://raw.githubusercontent.com/ollupi/ollupi-docs/main/docs/public/logo/logo.svg" width="240">
  </picture>
</h1>

[English](README.md) | [简体中文](README.zh-CN.md)

**Ollupi is a Go runtime for large-scale cloud agent services.** Conversations can last days. Execution slots are assigned while work can advance. Users on a shard share a pool that schedules conversations, subagents and scheduled turns together.

> **One shard held 85,000 idle WebSocket connections for 180 seconds with zero observed disconnects.** [See the benchmark](#websocket-connection-capacity)

[Runtime design](https://0xfakespike.github.io/ollupi-docs/intro/why) · [Multi-user lab](https://0xfakespike.github.io/ollupi-docs/app/experiment) · [Engineering journal](https://0xfakespike.github.io/ollupi-docs/journal/) · [Desktop and iOS applications](https://0xfakespike.github.io/ollupi-docs/app/clients)

## Three problems in a shared service

- **Long-lived state.** SQLite logs retain conversations. Approval and report waits release slots. The loop shares a process while a sandbox handles files and commands.
- **Contention.** Agent execution, model requests and tools have separate limits. Sessions waiting for a model release their agent slots but still count toward the scheduler’s shared session limit.
- **Side effects during failure.** Calls record their start before execution. Recovery surfaces unknown outcomes. Leases and transactional epoch checks fence stale writers after shard takeover.

## WebSocket connection capacity

![One shard held 85,000 idle connections for 180 seconds without a drop. At 90,000 it recorded 143 disconnects.](docs/images/bench-connections.svg)

The driver and gateway shared one Apple M6 (32 GiB). Each user connected over loopback and completed JSON-RPC `initialize`. Each 180-second hold included Ping/Pong heartbeats every 30 seconds. The test excluded TLS, agent turns and streaming output.

| Target connections | Final count (client / gateway) | Disconnect events | Shard RSS |
| ---: | ---: | ---: | ---: |
| 80,000 | 80,000 / 80,000 | 0 | 4.71 GiB |
| 85,000 | 85,000 / 85,000 | 0 | 4.82 GiB |
| 90,000 | 89,998 / 89,999 | 143 | 5.04 GiB |

At 90,000 connections the gateway recorded 143 heartbeat timeout closures. Most sockets reconnected. A [separate application traffic test](bench/results/v0.35.19/README.md#shards) ran 4,096 sessions over 64 WebSockets. Neither run measured throughput with 85,000 active senders.

[Results and heartbeat analysis](bench/README.md#websocket-connection-capacity) · [Raw log](bench/results/conns-2026-12-18/ladder.log)

## Asynchronous scheduling under load

With 32 agent slots and 32 concurrent simulated model calls, increasing concurrency from 128 to 512 sessions raised throughput from **38.5 to 40.6 turns/s**. Turn P99 rose from **3.5 to 12.8 seconds**. Each turn made three simulated model requests and two foreground tool calls.

![Throughput and turn P99 at 32 to 512 concurrent sessions](docs/images/bench-stress-capacity.svg)

[18 December 2026 results](bench/README.md#asynchronous-scheduling) · [Raw runs](bench/results/stress-2026-12-18/runs.log) · [Historical suite](bench/results/v0.35.19/README.md)

These runs used snapshot `d1f258b` on an Apple M6 and called the Host directly. A separate burst of 4,096 sessions finished in 20.4 seconds with one simulated request per session and no tools. The v0.35.19 run on an Apple M1 used a multi-step workload, so the rates are not directly comparable.

## Choose an integration

| Goal | Start here | Verify |
|---|---|---|
| Run a server | [Connect a sandbox and start the gateway](https://0xfakespike.github.io/ollupi-docs/operate/server) | Desktop can connect, call a model and read a workspace file |
| Embed in Go | [Runnable example](examples/quickstart/main.go) · [Host guide](https://0xfakespike.github.io/ollupi-docs/integrate/embed) | Receive a feed event and read back a completed turn |
| Change the runtime | [Contributor map in Chinese](docs/README.md) | Relevant packages and gateway contract tests pass |

## Follow a message

1. **Submit.** The gateway passes the request to `app`. A new thread, approval policy and first turn can commit together. Reuse request keys when retrying subsequent messages and steering.
2. **Run.** Schedulers read runnable work from the database. Agent slots, per-model concurrency and a tool pool shared by foreground and background calls have separate limits. Schedules message existing threads. Subagents run in their own threads.
3. **Wait.** Approvals, questions, device calls and background reports can release conversation slots. A connected device supplies the browser. The selected environment’s sandbox handles files and commands.
4. **Recover.** After restart the runtime scans for runnable work. A started tool with no recorded result may already have changed external state. Ollupi reports the interruption and skips automatic replay. Inspect effects before retrying.

![Single-shard architecture. The gateway submits commands through app. The feed wakes the agent and tool schedulers. Model and tool results return to SQLite.](docs/images/message-path.svg)

[View components and feed subscribers](docs/images/architecture.svg) · [Trace a turn in detail (Chinese)](docs/event-flow.md#一轮对话)

## Verify from source

Use the Go toolchain in [go.mod](go.mod), CGO and a C compiler. SQLite requires FTS5. These checks need no model credentials.

```bash
go test -tags sqlite_fts5 ./cmd/ollupi ./app ./gateway ./prompt
go build -tags sqlite_fts5 -o ./ollupi-server ./cmd/ollupi
```

Standalone startup also requires an external sandbox. A new catalog is empty. An operator can add models from Desktop. **Gateway secret holders can select existing profiles.** Authenticate individual users in the host or router for deployments spanning trust boundaries. Restrict access to the deployment database, which contains plaintext API keys and sandbox tokens.

## Evaluation

[Capacity experiments](bench/README.md) measure scheduling, resource use and recovery with simulated models and tools. The [multi-user experiment](bench/README.md#shared-session-limit) shows how a shared session limit affects wait times. For task completion see [Terminal-Bench](eval/README.md). [RSI](docs/rsi.md) is an experimental tool for learning from past runs.

[Documentation](https://0xfakespike.github.io/ollupi-docs/) · [Desktop](https://github.com/ollupi/ollupi-desktop) · [iOS](https://github.com/ollupi/ollupi-ios) · [MIT](LICENSE)
