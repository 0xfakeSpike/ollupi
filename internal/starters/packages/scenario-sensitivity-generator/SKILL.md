---
name: scenario-sensitivity-generator
short_description: 分析模型情景与参数敏感性
description: Test how uncertain inputs and linked assumptions affect a model.
---

Reproduce the base case before perturbing it. Keep observed inputs, assumed ranges and formula outputs separate. Perturb one variable at a time with units stated, then construct internally consistent joint scenarios for dependent drivers.

Recalculate at endpoints, test whether changes are monotonic, and locate any threshold that changes the decision. Reconcile the base row to the original. Report unrealistic combinations and discontinuities. Only present probabilities when their basis is documented.
