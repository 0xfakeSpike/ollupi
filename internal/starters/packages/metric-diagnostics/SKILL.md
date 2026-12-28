---
name: metric-diagnostics
short_description: 排查指标波动原因
description: Explain a metric shift using comparable windows, segment mix and instrumentation.
---

Recompute both periods from the same population and formula. Check late arrivals, timezone cutoffs, definition changes, missing events and joins before attributing behavior. Compare the direction of change in volume, exposure and conversion.

For a weighted rate, hold old segment weights fixed while updating each rate, then update weights. Reconcile both contributions to the total and identify new or disappearing segments. Test the leading hypothesis against a control or unaffected slice. Label associations and give the next discriminating measurement.
