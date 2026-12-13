<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/0xfakeSpike/ollupi-desktop/main/assets/brand/logo-dark.svg">
    <img alt="Ollupi" src="https://raw.githubusercontent.com/0xfakeSpike/ollupi-desktop/main/assets/brand/logo.svg" width="240">
  </picture>
</h1>

[English](README.md) | [简体中文](README.zh-CN.md)

**Ollupi is a Go runtime for large-scale cloud agent services.** Conversations can last days. Execution slots are assigned while work can advance. Users on a shard share a pool that schedules conversations, subagents and scheduled turns together.

[Runtime design](https://0xfakespike.github.io/ollupi-docs/intro/why) · [Multi-user lab](https://0xfakespike.github.io/ollupi-docs/app/experiment) · [Engineering journal](https://0xfakespike.github.io/ollupi-docs/journal/) · [Desktop and iOS applications](https://0xfakespike.github.io/ollupi-docs/app/clients)

## Three problems in a shared service

- **Long-lived state.** SQLite logs retain conversations. Approval and report waits release slots. The loop shares a process while a sandbox handles files and commands.
- **Contention.** Conversations, in-flight model requests and background tools have independent limits. Per-user caps leave room for other users while a heavy account queues for its own model permits.
- **Side effects during failure.** Calls record their start before execution. Recovery surfaces unknown outcomes. Leases and transactional epoch checks fence stale writers after shard takeover.

In [single-machine simulations](bench/results/v0.35.19/README.md), 50,000 sessions waiting for users held 68.3 MiB of process RSS. A separate 4,096-session run reached 94 turns/s. Both used v0.35.19 on an eight-core Apple M1 with 16 GiB, one run per workload. Live providers, history length and execution environments affect results.

## Choose an integration

| Goal | Start here | Verify |
|---|---|---|
| Run a server | [Connect a sandbox and start the gateway](https://0xfakespike.github.io/ollupi-docs/operate/server) | Desktop can connect, call a model and read a workspace file |
| Embed in Go | [Runnable example](examples/quickstart/main.go) · [Host guide](https://0xfakespike.github.io/ollupi-docs/integrate/embed) | Receive a feed event and read back a completed turn |
| Change the runtime | [Contributor map in Chinese](docs/README.md) | Relevant packages and gateway contract tests pass |

## Follow a message

1. **Submit.** The gateway passes the request to `app`. A new thread, approval policy and first turn can commit together. Reuse request keys when retrying subsequent messages and steering.
2. **Run.** Schedulers read runnable work from the database. Conversation slots, per-model concurrency and background tool slots have separate limits. Schedules message existing threads. Subagents run in their own threads.
3. **Wait.** Approvals, questions, device calls and background reports can release conversation slots. A connected device supplies the browser. The selected environment’s sandbox handles files and commands.
4. **Recover.** After restart the runtime scans for runnable work. A started tool with no recorded result may already have changed external state. Ollupi reports the interruption and skips automatic replay. Inspect effects before retrying.

![Ollupi persistence and scheduling](docs/images/architecture.svg)

## Verify from source

Use the Go toolchain in [go.mod](go.mod), CGO and a C compiler. SQLite requires FTS5. These checks need no model credentials.

```bash
go test -tags sqlite_fts5 ./cmd/ollupi ./app ./gateway ./prompt
go build -tags sqlite_fts5 -o ./ollupi-server ./cmd/ollupi
```

Standalone startup also requires an external sandbox. A new catalog is empty. An operator can add models from Desktop. **Gateway secret holders can select existing profiles.** Authenticate individual users in the host or router for deployments spanning trust boundaries. Restrict access to the deployment database, which contains plaintext API keys and sandbox tokens.

## Evaluation

[Capacity experiments](bench/README.md) measure scheduling, resource use and recovery with simulated models and tools. [v0.35.19 results](bench/results/v0.35.19/README.md) document the hardware and workload. For task completion see [Terminal-Bench](eval/README.md). [RSI](docs/rsi.md) is an experimental tool for learning from past runs.

[Documentation](https://0xfakespike.github.io/ollupi-docs/) · [MIT](LICENSE)
