---
name: build-dashboard
short_description: 制作交互式指标看板
description: Build a dashboard with reconciled metrics, filters and interactive states.
---

Identify the decision and the grain of the source. Before rendering, calculate control totals for the default selection and a narrow slice. Document timezone, units, exclusions and refresh time. Keep secrets and private raw records out of client bundles.

Implement with the project's components and data access layer. Make active filters, stale data, loading, empty results and errors distinguishable. Exercise cross-filtering, reset, keyboard navigation and a narrow viewport. Compare visible numbers against both control totals and check that a refresh preserves intended state.
