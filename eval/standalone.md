# Ollupi standalone evaluation harness

Use these two static executables together **only in a disposable, isolated Linux task container**. The container profile relies on the container for isolation. Do not mount personal files, the Docker socket or host credentials. Use a temporary token scoped to the evaluation proxy. The agent runs unattended as the task user.

Extract the archive into an empty directory such as `/installed-agent`. Run the following from the task working directory, with a writable `/logs/agent`, a task file and an OpenAI-compatible Chat Completions endpoint. Supply `OLLUPI_API_KEY`, `OLLUPI_BASE_URL` (including the API path) and `OLLUPI_MODEL` through the environment.

```sh
export OLLUPI_EVAL_PROFILE=container
/installed-agent/ollupi-eval --version
/installed-agent/ollupi-eval --check-sandbox
OLLUPI_CONTEXT=262144 OLLUPI_OUTPUT=32768 /installed-agent/ollupi-eval \
  --task-file /tmp/task.txt --reasoning-effort high \
  --atif-trajectory /logs/agent/trajectory.json
```

- `--task-file -` reads stdin as one task. Without the flag, `OLLUPI_INSTRUCTION` keeps the existing multi-turn separator.
- `--reasoning-effort` overrides `OLLUPI_REASONING_EFFORT`. Choose a value supported by your endpoint among `none`, `minimal`, `low`, `medium`, `high`, `xhigh` and `max`. Omit it or use `default` to leave the request field unset. This setting is specific to the OpenAI-compatible API. Invalid values fail before a model call. The endpoint can still reject an unsupported effort. Ollupi sends no `thinking_token_budget`. Set a separate thinking ceiling on the server if needed. The total output limit still includes reasoning and visible output.
- Set `OLLUPI_CONTEXT` and `OLLUPI_OUTPUT` to the supplied route limits. The process uses the supplied model identifier verbatim. The endpoint may also receive a model metadata request.
- The ATIF v1.7 file is replaced atomically as work progresses. Each thread has its own steps and token totals. Child trajectories are embedded and linked to their launch calls. Interrupted work can have pending tools, incomplete token counts or an in-progress status. No cost is estimated.
- Treat all logs as sensitive. ATIF includes the task, initial system instructions, visible messages, tool arguments, results, errors and summaries. It omits private reasoning text and raw provider payloads. Review it before publication. The optional legacy `--out` flag additionally saves raw internal records and prompts. Keep those files private.
