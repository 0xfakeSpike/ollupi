---
name: "jupyter-notebook"
short_description: 创建和编辑 Jupyter 笔记本
description: "Use when the user asks to create, scaffold, or edit Jupyter notebooks (`.ipynb`) for experiments, explorations, or tutorials; prefer the bundled templates and run the helper script `new_notebook.py` to generate a clean starting notebook."
---

Read upstream.md for the notebook workflow. Resolve scripts/new_notebook.py and its templates from the directory returned by activate_skill. Use that script as JUPYTER_NOTEBOOK_CLI and skip the Codex home setup. Inspect untrusted notebooks before executing cells.
