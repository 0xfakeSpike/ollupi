# Terminal-Bench 2.0 · 本地 Qwen4 · 旧版批次

本批次已结束。两道暂停题和所有未正式通过的题已转入[新版评测](../2026-12-14-terminal-bench-recovery/status.md)。以下数据保留旧版计数。

通过 27 · 未通过 41 · 重放通过 1 · 重放未通过 2 · 未判分 8 · 待运行 2 · 未纳入 8

共 89 题，纳入 81 题。最后一次状态更新于 2026-12-14T13:27:43+08:00。

用时为 Agent 执行秒数。输入 Token 包含命中缓存的部分。重放成绩来自首次作答留存的修改，在相同任务镜像中重新运行原测试。原批次的判分超时仍保留。详见[测量说明](README.md)和[原始汇总](progress.json)。

| 状态 | 任务 | 秒 | 工具调用 | 输入 Token | 输出 Token | 异常 | 本地任务目录名 |
|---|---|---:|---:|---:|---:|---|---|
| 通过 | log-summary-date-ranges | 56.7 | 6 | 106390 | 1912 |  | 2026-12-13__17-33-tb-log |
| 通过 | fix-git | 77.57 | 18 | 152491 | 3316 |  | 2026-12-13__17-34-tb-fix |
| 重放通过 | overfull-hbox | 296.74 | 17 | 311814 | 7185 | VerifierTimeoutError | 2026-12-13__17-37-34-tb-overfull-hbox |
| 通过 | regex-log | 383.56 | 20 | 486545 | 23769 |  | 2026-12-13__17-39-19-tb-regex-log |
| 通过 | prove-plus-comm | 86.91 | 9 | 115091 | 4813 |  | 2026-12-13__17-48-49-tb-prove-plus-comm |
| 通过 | cancel-async-tasks | 168.4 | 10 | 120861 | 6751 |  | 2026-12-13__17-54-26-tb-cancel-async-tasks |
| 未通过 | sqlite-db-truncate | 215.49 | 11 | 133240 | 4081 | NonZeroAgentExitCodeError | 2026-12-13__17-55-51-tb-sqlite-db-truncate |
| 通过 | openssl-selfsigned-cert | 120.13 | 9 | 96857 | 2392 |  | 2026-12-13__18-01-46-tb-openssl-selfsigned-cert |
| 通过 | extract-elf | 422.44 | 14 | 236872 | 10289 |  | 2026-12-13__18-04-52-tb-extract-elf |
| 通过 | constraints-scheduling | 123.5 | 15 | 207493 | 5616 |  | 2026-12-13__22-42-05-tb-constraints-scheduling |
| 通过 | modernize-scientific-stack | 71.82 | 6 | 40281 | 1284 |  | 2026-12-13__22-42-10-tb-modernize-scientific-stack |
| 未判分 | adaptive-rejection-sampler | 900.04 | 3 | 26152 | 306 | AgentTimeoutError | 2026-12-13__22-45-41-tb-adaptive-rejection-sampler |
| 未判分 | build-pmars | 900.19 | 6 | 56215 | 5179 | AgentTimeoutError | 2026-12-13__22-49-42-tb-build-pmars |
| 未通过 | configure-git-webserver | 900.04 | 15 | 114434 | 3948 | AgentTimeoutError | 2026-12-13__23-05-28-tb-configure-git-webserver |
| 未通过 | build-cython-ext | 900.02 | 23 | 237975 | 5438 | AgentTimeoutError | 2026-12-13__23-05-44-tb-build-cython-ext |
| 通过 | db-wal-recovery | 251.31 | 9 | 101983 | 2088 |  | 2026-12-13__23-23-55-tb-db-wal-recovery |
| 未通过 | chess-best-move | 414.38 | 17 | 170623 | 5698 | NonZeroAgentExitCodeError | 2026-12-13__23-24-00-tb-chess-best-move |
| 通过 | model-extraction-relu-logits | 635.51 | 24 | 795013 | 24900 |  | 2026-12-13__23-32-21-tb-model-extraction-relu-logits |
| 未通过 | polyglot-c-py | 469.37 | 10 | 134746 | 12413 |  | 2026-12-13__23-35-21-tb-polyglot-c-py |
| 未判分 | tune-mjcf | 900.04 | 40 | 792630 | 14434 | AgentTimeoutError | 2026-12-13__23-44-42-tb-tune-mjcf |
| 未通过 | torch-pipeline-parallelism | 146.54 | 3 | 25684 | 321 | NonZeroAgentExitCodeError | 2026-12-13__23-48-23-tb-torch-pipeline-parallelism |
| 通过 | git-multibranch | 510.49 | 30 | 389813 | 9753 |  | 2026-12-13__23-58-29-tb-git-multibranch |
| 未通过 | polyglot-rust-c | 150.7 | 0 | 0 | 0 | NonZeroAgentExitCodeError | 2026-12-14__00-02-04-tb-polyglot-rust-c |
| 未通过 | count-dataset-tokens | 900.06 | 16 | 200456 | 2683 | AgentTimeoutError | 2026-12-14__00-06-05-tb-count-dataset-tokens |
| 未通过 | gcode-to-text | 900.04 | 26 | 502638 | 16652 | AgentTimeoutError | 2026-12-14__00-08-41-tb-gcode-to-text |
| 通过 | git-leak-recovery | 785.21 | 19 | 157521 | 2943 |  | 2026-12-14__00-22-17-tb-git-leak-recovery |
| 通过 | headless-terminal | 617.69 | 11 | 145218 | 6436 |  | 2026-12-14__00-25-18-tb-headless-terminal |
| 未通过 | kv-store-grpc | 900.01 | 6 | 44283 | 658 | AgentTimeoutError | 2026-12-14__00-39-51-tb-kv-store-grpc |
| 未通过 | largest-eigenval | 900.0 | 13 | 115067 | 8464 | AgentTimeoutError | 2026-12-14__00-45-15-tb-largest-eigenval |
| 未通过 | make-doom-for-mips | 900.03 | 25 | 1008572 | 17105 | AgentTimeoutError | 2026-12-14__00-58-38-tb-make-doom-for-mips |
| 通过 | nginx-request-logging | 315.55 | 6 | 72921 | 3360 |  | 2026-12-14__01-03-54-tb-nginx-request-logging |
| 通过 | pypi-server | 706.73 | 18 | 164805 | 3978 |  | 2026-12-14__01-10-20-tb-pypi-server |
| 重放未通过 | query-optimize | 900.02 | 14 | 136172 | 6060 | AgentTimeoutError | 2026-12-14__01-19-12-tb-query-optimize |
| 未通过 | raman-fitting | 900.02 | 15 | 194104 | 8477 | AgentTimeoutError | 2026-12-14__01-23-57-tb-raman-fitting |
| 未通过 | sanitize-git-repo | 900.02 | 27 | 517079 | 6336 | AgentTimeoutError | 2026-12-14__01-40-04-tb-sanitize-git-repo |
| 通过 | sparql-university | 842.84 | 18 | 323845 | 9250 |  | 2026-12-14__01-49-44-tb-sparql-university |
| 通过 | sqlite-with-gcov | 633.64 | 15 | 140631 | 3651 |  | 2026-12-14__01-57-39-tb-sqlite-with-gcov |
| 通过 | torch-tensor-parallelism | 900.02 | 13 | 235841 | 14982 | AgentTimeoutError | 2026-12-14__02-05-30-tb-torch-tensor-parallelism |
| 未判分 | pytorch-model-cli | 900.08 | 16 | 149239 | 4488 | AgentTimeoutError | 2026-12-14__02-09-45-tb-pytorch-model-cli |
| 未通过 | write-compressor | 211.2 | 2 | 8062 | 67 | NonZeroAgentExitCodeError | 2026-12-14__02-26-41-tb-write-compressor |
| 未通过 | caffe-cifar-10 | 1200.28 | 5 | 46206 | 1958 | AgentTimeoutError | 2026-12-14__02-29-42-tb-caffe-cifar-10 |
| 未通过 | code-from-image | 1200.39 | 15 | 150947 | 3711 | AgentTimeoutError | 2026-12-14__02-40-13-tb-code-from-image |
| 未通过 | large-scale-text-editing | 765.07 | 14 | 152661 | 8284 | NonZeroAgentExitCodeError | 2026-12-14__02-53-40-tb-large-scale-text-editing |
| 未通过 | custom-memory-heap-crash | 1800.36 | 18 | 315848 | 11897 | AgentTimeoutError | 2026-12-14__03-06-18-tb-custom-memory-heap-crash |
| 未通过 | extract-moves-from-video | 1800.42 | 16 | 164788 | 3348 | AgentTimeoutError | 2026-12-14__03-31-19-tb-extract-moves-from-video |
| 未判分 | hf-model-inference | 900.59 | 4 | 25970 | 545 | AgentTimeoutError | 2026-12-14__03-58-33-tb-hf-model-inference |
| 未通过 | feal-differential-cryptanalysis | 316.82 | 1 | 8103 | 39 | NonZeroAgentExitCodeError | 2026-12-14__04-25-05-tb-feal-differential-cryptanalysis |
| 未通过 | feal-linear-cryptanalysis | 315.99 | 3 | 8121 | 106 | NonZeroAgentExitCodeError | 2026-12-14__04-33-05-tb-feal-linear-cryptanalysis |
| 重放未通过 | filter-js-from-html | 1233.6 | 32 | 837110 | 22959 | VerifierTimeoutError | 2026-12-14__04-47-44-tb-filter-js-from-html |
| 未通过 | llm-inference-batching-scheduler | 1800.04 | 25 | 904062 | 37218 | AgentTimeoutError | 2026-12-14__04-53-21-tb-llm-inference-batching-scheduler |
| 未通过 | mailman | 1800.3 | 28 | 594313 | 28420 | AgentTimeoutError | 2026-12-14__05-24-24-tb-mailman |
| 未通过 | make-mips-interpreter | 1800.41 | 20 | 303237 | 8603 | AgentTimeoutError | 2026-12-14__05-25-44-tb-make-mips-interpreter |
| 未通过 | mteb-retrieve | 1075.36 | 12 | 126803 | 2223 |  | 2026-12-14__06-05-15-tb-mteb-retrieve |
| 未通过 | path-tracing | 1728.28 | 30 | 1222107 | 35504 | NonZeroAgentExitCodeError | 2026-12-14__06-07-31-tb-path-tracing |
| 未通过 | path-tracing-reverse | 333.4 | 19 | 473467 | 10826 | NonZeroAgentExitCodeError | 2026-12-14__06-38-20-tb-path-tracing-reverse |
| 未通过 | rstan-to-pystan | 1800.04 | 31 | 902264 | 18761 | AgentTimeoutError | 2026-12-14__06-47-52-tb-rstan-to-pystan |
| 未通过 | schemelike-metacircular-eval | 467.78 | 10 | 198520 | 9794 | NonZeroAgentExitCodeError | 2026-12-14__07-18-55-tb-schemelike-metacircular-eval |
| 通过 | reshard-c4-data | 783.89 | 21 | 652552 | 13705 |  | 2026-12-14__07-19-00-tb-reshard-c4-data |
| 通过 | bn-fit-modify | 1655.79 | 47 | 875293 | 14682 |  | 2026-12-14__07-31-11-tb-bn-fit-modify |
| 未通过 | circuit-fibsqrt | 183.94 | 2 | 8265 | 71 | NonZeroAgentExitCodeError | 2026-12-14__07-43-07-tb-circuit-fibsqrt |
| 通过 | distribution-search | 138.84 | 6 | 98532 | 7190 |  | 2026-12-14__07-50-38-tb-distribution-search |
| 未通过 | fix-ocaml-gc | 247.61 | 12 | 162814 | 1788 | NonZeroAgentExitCodeError | 2026-12-14__07-53-44-tb-fix-ocaml-gc |
| 未通过 | regex-chess | 193.81 | 2 | 8504 | 64 | NonZeroAgentExitCodeError | 2026-12-14__08-00-31-tb-regex-chess |
| 未通过 | video-processing | 3523.19 | 63 | 3416828 | 51199 |  | 2026-12-14__08-07-07-tb-video-processing |
| 未通过 | winning-avg-corewars | 1858.03 | 41 | 1031080 | 36737 | NonZeroAgentExitCodeError | 2026-12-14__08-10-43-tb-winning-avg-corewars |
| 通过 | build-pov-ray | 1416.51 | 49 | 1036941 | 13287 |  | 2026-12-14__08-43-02-tb-build-pov-ray |
| 未通过 | gpt2-codegolf | 900.04 | 21 | 516921 | 20588 | AgentTimeoutError | 2026-12-14__09-12-25-tb-gpt2-codegolf |
| 通过 | merge-diff-arc-agi-task | 900.02 | 13 | 185018 | 5918 | AgentTimeoutError | 2026-12-14__09-15-13-tb-merge-diff-arc-agi-task |
| 未判分 | qemu-alpine-ssh | 900.1 | 16 | 218717 | 9676 | AgentTimeoutError | 2026-12-14__09-29-11-tb-qemu-alpine-ssh |
| 未判分 | qemu-startup | 900.08 | 29 | 771916 | 30328 | AgentTimeoutError | 2026-12-14__09-32-31-tb-qemu-startup |
| 通过 | financial-document-processor | 476.18 | 13 | 189502 | 6893 |  | 2026-12-14__09-45-27-tb-financial-document-processor |
| 未通过 | compile-compcert | 2400.15 | 26 | 456645 | 10373 | AgentTimeoutError | 2026-12-14__09-48-27-tb-compile-compcert |
| 未通过 | mteb-leaderboard | 3093.17 | 55 | 2457834 | 19514 |  | 2026-12-14__10-01-18-tb-mteb-leaderboard |
| 通过 | portfolio-optimization | 1128.31 | 13 | 149457 | 5507 |  | 2026-12-14__10-29-45-tb-portfolio-optimization |
| 未通过 | train-fasttext | 3600.04 | 35 | 777198 | 8311 | AgentTimeoutError | 2026-12-14__10-54-17-tb-train-fasttext |
| 通过 | pytorch-model-recovery | 277.42 | 11 | 137195 | 6817 |  | 2026-12-14__11-17-00-tb-pytorch-model-recovery |
| 未判分 | install-windows-3.11 | 2408.06 | 83 | 4110746 | 53870 | NonZeroAgentExitCodeError | 2026-12-14__12-06-44-tb-install-windows-3.11 |
| 未通过 | sam-cell-seg | 2575.04 | 38 | 855765 | 19772 | NonZeroAgentExitCodeError | 2026-12-14__12-06-49-tb-sam-cell-seg |
| 未通过 | mcmc-sampling-stan | 1208.25 | 11 | 133664 | 4054 |  | 2026-12-14__13-04-10-tb-mcmc-sampling-stan |
| 未纳入 | break-filter-js-from-html |  |  |  |  |  |  |
| 待运行 | cobol-modernization |  |  |  |  |  |  |
| 未纳入 | crack-7z-hash |  |  |  |  |  |  |
| 未纳入 | dna-assembly |  |  |  |  |  |  |
| 未纳入 | dna-insert |  |  |  |  |  |  |
| 未纳入 | fix-code-vulnerability |  |  |  |  |  |  |
| 待运行 | multi-source-data-merger |  |  |  |  |  |  |
| 未纳入 | password-recovery |  |  |  |  |  |  |
| 未纳入 | protein-assembly |  |  |  |  |  |  |
| 未纳入 | vulnerable-secret |  |  |  |  |  |  |
