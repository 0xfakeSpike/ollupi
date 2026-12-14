# Terminal-Bench 2.0 · Ollupi 更新后复测

已暂停。新版已结束 **16/54** 道，剩余 **38** 道。保存时间 2026-12-14T16:46:44+08:00。

通过 3 · 未通过 9 · 未判分 4 · 中断待续 3 · 其余待运行 35

两版累计有 30/81 道取得过正式通过结果。旧版已通过的 27 道不重复测试。另有 8 道未纳入。累计数不能作为新版单次通过率。

| 旧版分组 | 计划 | 已结束 | 通过 | 未通过 | 未判分 |
|---|---:|---:|---:|---:|---:|
| 暂停待续 | 2 | 2 | 1 | 1 | 0 |
| 输出截断 | 15 | 3 | 0 | 3 | 0 |
| 未通过 | 26 | 0 | 0 | 0 | 0 |
| 未判分 | 11 | 11 | 2 | 5 | 4 |

截断、恢复和恢复失败均按运行日志事件计数。恢复只代表模型继续响应，任务结果由判分器决定。旧版重放未计入正式通过。详见[测量说明](README.md)和[原始汇总](progress.json)。

| 新版状态 | 任务 | 旧版 | 执行秒数 | 工具调用 | 截断 | 恢复 | 恢复失败 | 异常 | 运行目录 |
|---|---|---|---:|---:|---:|---:|---:|---|---|
| 中断待续 | torch-pipeline-parallelism | 输出截断 |  |  |  |  |  |  | 2026-12-14__16-19-54-tb2-torch-pipeline-parallelism |
| 中断待续 | write-compressor | 输出截断 |  |  |  |  |  |  | 2026-12-14__16-32-08-tb2-write-compressor |
| 中断待续 | feal-differential-cryptanalysis | 输出截断 |  |  |  |  |  |  | 2026-12-14__16-33-38-tb2-feal-differential-cryptanalysis |
| 未通过 | cobol-modernization | 暂停待续 | 900.04 | 33 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__13-30-48-tb2-cobol-modernization |
| 通过 | multi-source-data-merger | 暂停待续 | 119.45 | 6 | 0 | 0 | 0 |  | 2026-12-14__13-30-53-tb2-multi-source-data-merger |
| 未通过 | adaptive-rejection-sampler | 未判分 | 900.05 | 5 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__13-46-45-tb2-adaptive-rejection-sampler |
| 通过 | build-pmars | 未判分 | 900.12 | 12 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__13-46-50-tb2-build-pmars |
| 未通过 | hf-model-inference | 未判分 | 900.04 | 5 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__14-03-33-tb2-hf-model-inference |
| 未判分 | pytorch-model-cli | 未判分 | 900.04 | 18 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__14-11-13-tb2-pytorch-model-cli |
| 未通过 | qemu-alpine-ssh | 未判分 | 900.24 | 19 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__14-21-46-tb2-qemu-alpine-ssh |
| 未判分 | qemu-startup | 未判分 | 900.32 | 27 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__14-42-05-tb2-qemu-startup |
| 未判分 | tune-mjcf | 未判分 | 900.58 | 37 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__14-44-26-tb2-tune-mjcf |
| 未通过 | install-windows-3.11 | 未判分 | 3600.02 | 71 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__15-14-08-tb2-install-windows-3.11 |
| 通过 | overfull-hbox | 未判分 | 621.03 | 19 | 0 | 0 | 0 |  | 2026-12-14__15-15-23-tb2-overfull-hbox |
| 未判分 | query-optimize | 未判分 | 304.54 | 19 | 0 | 0 | 0 | VerifierTimeoutError | 2026-12-14__15-32-55-tb2-query-optimize |
| 未通过 | filter-js-from-html | 未判分 | 299.43 | 10 | 0 | 0 | 0 |  | 2026-12-14__15-38-17-tb2-filter-js-from-html |
| 未通过 | chess-best-move | 输出截断 | 900.49 | 46 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__15-53-23-tb2-chess-best-move |
| 未通过 | polyglot-rust-c | 输出截断 | 446.36 | 4 | 0 | 0 | 0 |  | 2026-12-14__16-09-06-tb2-polyglot-rust-c |
| 未通过 | sqlite-db-truncate | 输出截断 | 900.37 | 12 | 0 | 0 | 0 | AgentTimeoutError | 2026-12-14__16-16-43-tb2-sqlite-db-truncate |
| 镜像就绪 | feal-linear-cryptanalysis | 输出截断 |  |  |  |  |  |  |  |
| 镜像就绪 | path-tracing | 输出截断 |  |  |  |  |  |  |  |
| 镜像就绪 | path-tracing-reverse | 输出截断 |  |  |  |  |  |  |  |
| 镜像就绪 | schemelike-metacircular-eval | 输出截断 |  |  |  |  |  |  |  |
| 镜像就绪 | circuit-fibsqrt | 输出截断 |  |  |  |  |  |  |  |
| 镜像就绪 | fix-ocaml-gc | 输出截断 |  |  |  |  |  |  |  |
| 镜像就绪 | regex-chess | 输出截断 |  |  |  |  |  |  |  |
| 镜像就绪 | winning-avg-corewars | 输出截断 |  |  |  |  |  |  |  |
| 镜像就绪 | sam-cell-seg | 输出截断 |  |  |  |  |  |  |  |
| 镜像就绪 | build-cython-ext | 未通过 |  |  |  |  |  |  |  |
| 待运行 | configure-git-webserver | 未通过 |  |  |  |  |  |  |  |
| 待运行 | count-dataset-tokens | 未通过 |  |  |  |  |  |  |  |
| 待运行 | gcode-to-text | 未通过 |  |  |  |  |  |  |  |
| 待运行 | gpt2-codegolf | 未通过 |  |  |  |  |  |  |  |
| 待运行 | kv-store-grpc | 未通过 |  |  |  |  |  |  |  |
| 待运行 | largest-eigenval | 未通过 |  |  |  |  |  |  |  |
| 待运行 | make-doom-for-mips | 未通过 |  |  |  |  |  |  |  |
| 待运行 | polyglot-c-py | 未通过 |  |  |  |  |  |  |  |
| 待运行 | raman-fitting | 未通过 |  |  |  |  |  |  |  |
| 待运行 | sanitize-git-repo | 未通过 |  |  |  |  |  |  |  |
| 待运行 | caffe-cifar-10 | 未通过 |  |  |  |  |  |  |  |
| 待运行 | code-from-image | 未通过 |  |  |  |  |  |  |  |
| 待运行 | large-scale-text-editing | 未通过 |  |  |  |  |  |  |  |
| 待运行 | custom-memory-heap-crash | 未通过 |  |  |  |  |  |  |  |
| 待运行 | extract-moves-from-video | 未通过 |  |  |  |  |  |  |  |
| 待运行 | llm-inference-batching-scheduler | 未通过 |  |  |  |  |  |  |  |
| 待运行 | mailman | 未通过 |  |  |  |  |  |  |  |
| 待运行 | make-mips-interpreter | 未通过 |  |  |  |  |  |  |  |
| 待运行 | mcmc-sampling-stan | 未通过 |  |  |  |  |  |  |  |
| 镜像就绪 | mteb-retrieve | 未通过 |  |  |  |  |  |  |  |
| 待运行 | rstan-to-pystan | 未通过 |  |  |  |  |  |  |  |
| 待运行 | compile-compcert | 未通过 |  |  |  |  |  |  |  |
| 镜像就绪 | mteb-leaderboard | 未通过 |  |  |  |  |  |  |  |
| 待运行 | train-fasttext | 未通过 |  |  |  |  |  |  |  |
| 待运行 | video-processing | 未通过 |  |  |  |  |  |  |  |
