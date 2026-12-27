# Ollupi 在 Terminal-Bench 4.1.0 上的 GitHub Actions 评测结果

[51929695918](https://github.com/0xfakeSpike/ollupi/actions/runs/51929695918) 运行了[清单](../../tb41-tasks.txt)中的 49 题。**2 题通过，45 题未通过，2 题未判分**。已判分通过率为 **4.26%（2/47）**，按全部覆盖题数计算为 **4.08%（2/49）**。

通过的两题是 `embedding-drift-monitor`（11/11）和 `vpp-loss-divergence`（5/5）。所有题共通过 357/888 项测试。题目按验证器判分，部分用例通过不计为整题通过。

详见[失败分析与逐题排查建议](failure-analysis.md)。不同题目的用例统计可能包含验证器自测或外层测试，不能直接用通过用例占比估算任务完成度。

## 异常与评测条件

- 45 道未通过题中，20 道记录了 `NonZeroAgentExitCodeError`，另外 25 道没有记录异常。产物没有保留模型 API 响应，无法确认异常退出原因。
- `risk-scorer-replay` 记录了 `NonZeroAgentExitCodeError`，`cumulative-layout-shift` 记录了 `ValueError`。两题均无测试用例结果，工作流汇总因此失败。其余 47 题已判分。
- 本次[运行脚本](../../tb41.py)将 Agent 作答时限设为原题的 **0.5 倍**。表中列出实际时限。每题运行一次，关闭自动重试。
- 采用 `terminal-bench/terminal-bench@4.1.0`、Harbor `0.25.0`、Ollupi `de33975`、`ollupi-sandbox-linux` `a0caabd`，模型为 `qwen4-35b-a3b`（上下文 131072 tokens），运行于 GitHub Actions `ubuntu-24.04`（`amd64` / `container`）。

## 逐题结果

查看[汇总数据](results.json)，或点击题名查看工具调用轨迹。

| 序号 | 题目 | 判分 | 通过用例 | 作答秒数 | 时限秒数 | 异常 |
|---:|---|---|---:|---:|---:|---|
| 1 | [`session-window-debug`](trials/session-window-debug.json) | 未通过 | 4/9 | 185.93 | 14400 | `NonZeroAgentExitCodeError` |
| 2 | [`wal-recovery-ordering`](trials/wal-recovery-ordering.json) | 未通过 | 95/97 | 331.51 | 14400 | — |
| 3 | [`embedding-drift-monitor`](trials/embedding-drift-monitor.json) | 通过 | 11/11 | 592.67 | 14400 | — |
| 4 | [`mvcc-lsm-compaction`](trials/mvcc-lsm-compaction.json) | 未通过 | 11/15 | 875.89 | 14400 | — |
| 5 | [`data-anonymization`](trials/data-anonymization.json) | 未通过 | 6/8 | 2366.39 | 14400 | — |
| 6 | [`batched-eval-parity`](trials/batched-eval-parity.json) | 未通过 | 1/5 | 841.17 | 14400 | — |
| 7 | [`bun-sourcemap-leak`](trials/bun-sourcemap-leak.json) | 未通过 | 27/37 | 497.7 | 14400 | — |
| 8 | [`cargo-flight-dispatch`](trials/cargo-flight-dispatch.json) | 未通过 | 0/40 | 603.62 | 14400 | — |
| 9 | [`coq-block-bound`](trials/coq-block-bound.json) | 未通过 | 2/3 | 250.77 | 14400 | — |
| 10 | [`fin-saccr-rwa`](trials/fin-saccr-rwa.json) | 未通过 | 0/24 | 103.53 | 14400 | — |
| 11 | [`foodstuff-beta-activity`](trials/foodstuff-beta-activity.json) | 未通过 | 9/13 | 126.2 | 14400 | — |
| 12 | [`freecad-impeller`](trials/freecad-impeller.json) | 未通过 | 1/2 | 592.15 | 14400 | — |
| 13 | [`freecad-platform-drawing`](trials/freecad-platform-drawing.json) | 未通过 | 0/3 | 1205.98 | 14400 | `NonZeroAgentExitCodeError` |
| 14 | [`freecad-spring-clip`](trials/freecad-spring-clip.json) | 未通过 | 0/2 | 347.51 | 14400 | `NonZeroAgentExitCodeError` |
| 15 | [`glycan-ms2-elucidation`](trials/glycan-ms2-elucidation.json) | 未通过 | 11/12 | 263.39 | 14400 | — |
| 16 | [`gsea-proteomics`](trials/gsea-proteomics.json) | 未通过 | 0/16 | 1662.78 | 14400 | `NonZeroAgentExitCodeError` |
| 17 | [`mp-checkpoint-consolidation`](trials/mp-checkpoint-consolidation.json) | 未通过 | 0/4 | 1.2 | 14400 | `NonZeroAgentExitCodeError` |
| 18 | [`ontology-kg-querying`](trials/ontology-kg-querying.json) | 未通过 | 8/13 | 1529.26 | 14400 | — |
| 19 | [`photonic-waveguide-routing`](trials/photonic-waveguide-routing.json) | 未通过 | 12/14 | 163.61 | 14400 | `NonZeroAgentExitCodeError` |
| 20 | [`production-planning`](trials/production-planning.json) | 未通过 | 1/20 | 210.4 | 14400 | `NonZeroAgentExitCodeError` |
| 21 | [`react-lead-form`](trials/react-lead-form.json) | 未通过 | 58/167 | 809.24 | 14400 | — |
| 22 | [`retro-console-soc`](trials/retro-console-soc.json) | 未通过 | 4/8 | 2946.44 | 14400 | — |
| 23 | [`risk-scorer-replay`](trials/risk-scorer-replay.json) | 未判分 | 0/0 | — | 14400 | `NonZeroAgentExitCodeError` |
| 24 | [`roy-polymorph-cn`](trials/roy-polymorph-cn.json) | 未通过 | 2/3 | 415.73 | 14400 | — |
| 25 | [`rs-archive-clone`](trials/rs-archive-clone.json) | 未通过 | 0/57 | 941.46 | 14400 | `NonZeroAgentExitCodeError` |
| 26 | [`sound-change-cascade`](trials/sound-change-cascade.json) | 未通过 | 5/7 | 966.7 | 14400 | — |
| 27 | [`vllm-deepseek-streaming`](trials/vllm-deepseek-streaming.json) | 未通过 | 3/7 | 176.84 | 14400 | `NonZeroAgentExitCodeError` |
| 28 | [`biped-contact-dynamics`](trials/biped-contact-dynamics.json) | 未通过 | 0/3 | 191.67 | 14400 | `NonZeroAgentExitCodeError` |
| 29 | [`cad-model`](trials/cad-model.json) | 未通过 | 2/8 | 614.61 | 14400 | — |
| 30 | [`hof-topology-interpenetration`](trials/hof-topology-interpenetration.json) | 未通过 | 0/38 | 456.99 | 14400 | `NonZeroAgentExitCodeError` |
| 31 | [`html-js-filter`](trials/html-js-filter.json) | 未通过 | 1/2 | 296.23 | 14400 | — |
| 32 | [`ks-solver-cpp`](trials/ks-solver-cpp.json) | 未通过 | 0/2 | 286.61 | 14400 | `NonZeroAgentExitCodeError` |
| 33 | [`layout-config-recreation`](trials/layout-config-recreation.json) | 未通过 | 1/12 | 830.87 | 14400 | `NonZeroAgentExitCodeError` |
| 34 | [`layout-config-recreation2`](trials/layout-config-recreation2.json) | 未通过 | 8/9 | 1772.17 | 14400 | — |
| 35 | [`pretrain-shard-corruption`](trials/pretrain-shard-corruption.json) | 未通过 | 7/12 | 2010.68 | 14400 | — |
| 36 | [`protein-autointerp-disulfide`](trials/protein-autointerp-disulfide.json) | 未通过 | 1/2 | 387.87 | 14400 | — |
| 37 | [`sglang-qwen-burst`](trials/sglang-qwen-burst.json) | 未通过 | 3/13 | 1137.7 | 14400 | `NonZeroAgentExitCodeError` |
| 38 | [`telecom-entity-resolution`](trials/telecom-entity-resolution.json) | 未通过 | 9/10 | 1527.13 | 14400 | `NonZeroAgentExitCodeError` |
| 39 | [`vba-userform-port`](trials/vba-userform-port.json) | 未通过 | 1/1 | 1557.04 | 14400 | — |
| 40 | [`vf2-speedup-networkx`](trials/vf2-speedup-networkx.json) | 未通过 | 0/60 | 382.87 | 14400 | `NonZeroAgentExitCodeError` |
| 41 | [`vpp-loss-divergence`](trials/vpp-loss-divergence.json) | 通过 | 5/5 | 1872.01 | 14400 | — |
| 42 | [`freight-dispatch-shift`](trials/freight-dispatch-shift.json) | 未通过 | 0/9 | 165.71 | 14400 | `NonZeroAgentExitCodeError` |
| 43 | [`heat-pump-warranty`](trials/heat-pump-warranty.json) | 未通过 | 1/21 | 441.53 | 14400 | `NonZeroAgentExitCodeError` |
| 44 | [`kv-live-surgery`](trials/kv-live-surgery.json) | 未通过 | 0/6 | 539.96 | 14400 | `NonZeroAgentExitCodeError` |
| 45 | [`nextjs-performance`](trials/nextjs-performance.json) | 未通过 | 3/7 | 792.02 | 14400 | — |
| 46 | [`ctr-optimization`](trials/ctr-optimization.json) | 未通过 | 3/4 | 561.66 | 14400 | — |
| 47 | [`cumulative-layout-shift`](trials/cumulative-layout-shift.json) | 未判分 | 0/0 | — | 14400 | `ValueError` |
| 48 | [`intrastat-meldung`](trials/intrastat-meldung.json) | 未通过 | 40/47 | 864.24 | 14400 | — |
| 49 | [`legacy-utility-triage`](trials/legacy-utility-triage.json) | 未通过 | 1/20 | 1228.3 | 14400 | `NonZeroAgentExitCodeError` |
