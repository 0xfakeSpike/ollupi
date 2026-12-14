# Offline agent probes with local Qwen4

On 13 December 2026, an Apple M6 ran the [local probe](../../README.md#local-offline-probe-on-macos) serially against a running Qwen4 endpoint. The build used v0.35.41 plus the local eval workspace fix, which binds each task folder directly. Both jobs used the same binary SHA-256 recorded in their JSON. The code-search fixture is Ollupi v0.35.1. Each trial had a fresh workspace, a 300-second agent timeout and access to the local model. The server cache could carry over between trials.

## First pass

[Ten offline tasks](offline.json) passed all 30 automated checks in 174.98 seconds of summed agent time. The traces contained 42 model responses and 68 tool calls. The model reported 431,355 input tokens including 380,896 cached tokens, and 10,116 output tokens. Summarizing 30 meeting notes took 6 responses and 32 tool calls, including 30 file reads.

The checks cover selected facts, numbers, file structure, unit tests and test-file integrity. Keyword matches can miss substantive errors. These observations describe the bundled synthetic tasks. They do not measure general task success, production latency or Terminal-Bench performance. The web task was excluded.

## Repeatability

The [second job](repeat.json) rotated through three tasks three times. The first pass is excluded from the ranges below. All nine trials passed their checks.

| Task | Passed | Agent seconds | Model responses | Input tokens including cache |
| --- | ---: | ---: | ---: | ---: |
| Fix invoice tests | 3/3 | 13.12–16.41 | 6–9 | 51,772–80,384 |
| Aggregate sales CSV | 3/3 | 7.17–20.25 | 3–4 | 25,665–80,826 |
| Three-message follow-up | 3/3 | 10.11–12.48 | 6–7 | 51,142–60,817 |

The CSV trials read 30, 20 and 2,000 lines with `read_file`. The last trial omitted a line limit and retried a command after supplying its arguments as a string. Both events are visible in the local trace. That trial took 20.25 s and used 80,826 input tokens. These three observations cannot isolate the effect of either event. The exported `read_lines` counts inclusive ranges reported by `read_file`, excluding shell commands. Raw logs remain under the ignored `eval/jobs` directory.

```sh
python3 eval/trace.py eval/jobs/2026-12-13__17-07-25-local/probe-csv-aggregate__3
```
