---
name: "web-interface"
description: "Build or change a web page or app interface and check how it looks. Use when a task touches components, layout, styles or what a user sees and clicks in a browser."
---

# Web interface

1. Read the project's components, design tokens and a neighbouring screen first. Reuse them; do not add a second button, colour or spacing scale.
2. When the change crosses the interface and the server, change both, and the types between them.
3. Cover the states the screen can be in: loading, empty, failed, and long or missing text.
4. Keep it usable by keyboard, with labels on controls and readable contrast.
5. Open it in a browser and look at a screenshot. When layout is at stake, look at a narrow and a wide width, and check the console for errors.
6. Run the project's type check and the tests of what you touched. Say which states and widths you looked at.
