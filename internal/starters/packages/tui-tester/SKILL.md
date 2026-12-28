---
name: tui-tester
short_description: 实测终端界面交互和重绘
description: Exercise terminal interfaces in an isolated PTY and check focus, redraws and exit.
---

Use a disposable directory and fresh terminal session with a unique name. Record terminal size, color support, locale and initial screen. Use synthetic input and a test account if needed. Leave other terminal sessions and daemons untouched.

Drive the actual key sequence. Wait for a distinctive screen state, then inspect visible cells, cursor position and exit status. Include resize, cancellation, long text or wide characters where relevant. Strip control sequences only for text assertions. Close just the process or session created for the test. Without a PTY, report which behaviors remain unverified.
