# Five users sharing sixteen slots

On 2026-12-13, six pairs of local runs used the [same Go revision and arguments](setup.json) on an Apple M6. The heavy user kept 64 sessions busy. Four others kept two each. Each key allowed two simultaneous calls. Simulated calls took 80 ms without jitter and tools took 10 ms. Each session submitted a new turn after completion for four seconds, then the driver waited for outstanding turns.

Each cell shows the median across six independent process runs and their observed range. Wait is measured from submission to receipt of the first model request. Each process contributes one P50 per group, regardless of its turn count.

| Metric | Shared pool, up to 16 per user | Up to 4 per user |
| --- | ---: | ---: |
| Other users, wait P50 (ms) | 5605.5 (3839–6261) | 10 (10–11) |
| Heavy user, wait P50 (ms) | 4878.5 (4680–5101) | 5955.5 (5946–5968) |
| Other users, completed turns | 9 (9–15) | 112 (112–112) |
| Heavy user, completed turns | 93 (92–94) | 96 (96–96) |

All six pairs showed lower median waits for the four other users and higher median waits for the heavy user. No turns failed. The closed loop changes the number of samples. With only 9–15 turns for the other users in a shared run, tail estimates are especially sensitive to individual observations.

Files are named by pair and position. Odd pairs start with the shared pool (`-user-slots 0`). Even pairs start at four. [Run or recompute the experiment](../../../README.md#v03541-repeated-fairness-experiment).
