"""Render the Ollupi documentation figures with Python's standard library.

Run python3 docs/images/figures.py. The connection, stress, soak and release
comparison charts read the archived benchmark output. Older figures use the
measurements transcribed below. The two standalone diagrams queues.svg and
ladder.svg are edited directly. Preserve the scale of measured data when
adding sketch details.
"""
import csv
import math
import os
import re

OUT = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(OUT))
SOAK_CSV = f"{ROOT}/bench/results/soak.csv"
W, PAD = 1600, 72

INK, MUTED, FAINT = "#202b39", "#475664", "#556370"
BLUE, MINT, GOLD, CORAL, LILAC = "#9cd5ff", "#91e4c3", "#ffc451", "#ff875a", "#c8bcff"
TINT, TINT_2, LINE = "#e1f3ff", "#c6f5e3", "#8296a2"
ROSE_TINT, ROSE_LINE = "#fff0df", "#c68e76"
GRID, RULE, BASE, PAPER = "#d4d9d5", "#bfc5c1", "#b7c5d2", "#fffbef"
FONT = '"Chalkboard SE", "Comic Sans MS", "Heiti SC", "PingFang SC", "Microsoft YaHei", Arial, sans-serif'
MONO = "ui-monospace, 'SF Mono', Menlo, monospace"
ENV = "Ollupi v0.18.0 · Apple M1 · 8 cores · 8 GB · one SQLite database · simulated model and tools"
SOURCE = "github.com/ollupi/ollupi"

# Hand-drawn version of the seated Ollupi wolf in ollupi-desktop/assets/brand.
# Its pointed ears, dark saddle and curled tail stay legible at icon size.
WOLF = """
<g transform="translate(-50 -53)" stroke="#202b39" stroke-width="2.9" stroke-linejoin="round" stroke-linecap="round">
<path fill="#df9753" d="M48 28Q49 17 56 5Q58 1 61 6L66 25Z"/>
<path fill="#ffe0a3" stroke="none" d="M54 21L59 10L62 22Z"/>
<path fill="#ecaa63" d="M23 94Q9 89 16 72Q21 62 34 54L31 52Q37 48 40 40
 Q35 26 32 9Q32 4 37 7Q46 12 52 21Q67 18 74 30L90 35Q97 38 90 44
 Q85 48 74 49Q67 56 68 69L71 86Q77 87 76 92Q76 96 70 96H63Q59 96 59 91
 Q58 97 53 97H27Z"/>
<path fill="#423851" stroke="none" d="M15 81Q12 67 36 54L34 52Q40 46 41 38L48 40
 Q49 51 38 62Q24 73 22 86Z"/>
<path fill="#fff1ce" stroke="none" d="M37 12Q42 15 48 24L41 28Z
 M50 44Q62 45 75 39L89 39Q90 45 73 48Q62 58 67 82Q53 74 55 62L50 65Q54 53 50 44Z"/>
<path fill="none" d="M59 91L57 75M45 70Q53 77 47 87Q54 86 55 92" stroke-width="2.2"/>
<path fill="#edab65" d="M20 76Q5 74 5 85Q5 97 24 99Q41 101 51 94
 Q55 90 51 87Q49 85 43 86Q27 89 20 76Z"/>
<path fill="#423851" stroke="none" d="M37 88L43 87Q51 85 51 90Q52 94 36 97L39 93L35 93Z"/>
<path fill="none" stroke="#fff7dc" stroke-width="2.8" d="M12 83Q14 80 18 81M46 31L48 30M52 28Q56 26 59 26"/>
<path fill="none" stroke="#70533e" stroke-width="1.6" d="M30 76L33 72M34 78L38 73M38 79L41 75"/>
<ellipse cx="58" cy="43" rx="5" ry="2.6" fill="#f77d56" stroke="none"/>
<ellipse cx="67" cy="34" rx="4.2" ry="5.3" fill="#202b39" stroke="none"/>
<circle cx="68.3" cy="32.1" r="1.45" fill="white" stroke="none"/>
<path fill="#202b39" stroke-width="1.8" d="M86 35Q96 34 93 40L90 42Q84 40 86 35Z"/>
<path fill="none" stroke-width="2.1" d="M71 43Q76 47 82 42"/>
<path fill="none" stroke-width="2.5" d="M79 21l5 -7M84 26l8 -3"/>
</g>"""


def esc(s):
    return s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


class Sheet:
    def __init__(self, width, height, title, scale=1):
        self.p = [
            f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {width} {height}" width="{width * scale}" height="{height * scale}" stroke-linecap="round" stroke-linejoin="round">',
            f'<title>{esc(title)}</title>',
            '<defs><pattern id="paper" width="15" height="15" patternUnits="userSpaceOnUse">'
            f'<rect width="15" height="15" fill="{PAPER}"/><circle cx="8" cy="7" r=".8" fill="#dbd7c9"/></pattern>'
            '<pattern id="hatch" width="10" height="10" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">'
            f'<rect width="10" height="10" fill="{PAPER}"/><path d="M0 0V10" stroke="{BASE}" stroke-width="3"/></pattern>'
            '<marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerUnits="userSpaceOnUse" markerWidth="12" markerHeight="12" orient="auto-start-reverse">'
            f'<path d="M0 1L9 5L0 9L2 5Z" fill="{INK}"/></marker></defs>',
            f'<rect width="{width}" height="{height}" fill="url(#paper)"/>',
            f'<style>text {{ font-family: {FONT}; fill: {INK}; font-weight: 600 }}</style>',
        ]

    def wolf(self, x, y, scale=1):
        self.add(f'<g transform="translate({x} {y}) scale({scale})">{WOLF}</g>')

    def highlight(self, x, y, width, color, stroke=11):
        self.add(f'<path d="M{x} {y}q{width * .5} -4 {width} -1" stroke="{color}" stroke-width="{stroke}" fill="none"/>')

    def add(self, s):
        self.p.append(s)

    def text(self, x, y, s, cls, anchor="start", style=""):
        st = f' style="{style}"' if style else ""
        self.p.append(f'<text class="{cls}" x="{x:.1f}" y="{y:.1f}" text-anchor="{anchor}"{st}>{esc(s)}</text>')

    def save(self, name):
        with open(f"{OUT}/{name}", "w") as f:
            f.write("\n".join(self.p + ["</svg>"]) + "\n")


class Figure(Sheet):
    def __init__(self, h, eyebrow, title, sub, foot_left, foot_right):
        super().__init__(W, h, title)
        self.add(f"""<style>
.eyebrow {{ font-size:17px; letter-spacing:2px }}
.title {{ font-size:34px; font-weight:700 }}
.sub, .hs {{ font-size:19px }}
.kpi {{ font-size:42px; font-weight:700 }}
.unit, .h {{ font-size:22px; font-weight:700 }}
.cap, .b, .lab, .val {{ font-size:17px }}
.sub, .cap, .s, .tick, .foot {{ fill:{MUTED} }}
.s, .chip, .foot {{ font-size:15px }}
.tick {{ font-size:16px }}
.code {{ font-family:{MONO} }}
</style>""")
        self.wolf(112, 78, 1.04)
        self.highlight(191, 58, 75, BLUE, 13)
        self.text(189, 59, eyebrow, "eyebrow")
        self.text(189, 106, title, "title")
        self.text(PAD, 152, sub, "sub")
        self.add(f'<path d="M{PAD} {h - 60}q730 -3 1456 0" fill="none" stroke="{MUTED}" stroke-width="1.8"/>')
        self.text(PAD, h - 28, foot_left, "foot")
        self.text(W - PAD, h - 28, foot_right, "foot", "end", f"font-family:{MONO}")

    def card(self, x, y, w, h, fill="#fffef8", stroke=INK, r=14, dash=False, sw=2):
        d = ' stroke-dasharray="8 6"' if dash else ""
        self.add(f'<rect x="{x+4}" y="{y+5}" width="{w}" height="{h}" rx="{r}" fill="{INK}" opacity=".12"/>')
        self.add(f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="{r}" fill="{fill}" stroke="{stroke}" stroke-width="{sw}"{d}/>')
        if w >= 210 and h >= 40:
            self.add(f'<path d="M{x+w-34} {y+h-8}l6 -8m2 8l8 -11m0 11l6 -8" fill="none" stroke="{FAINT}" stroke-width="1.6"/>')

    def block(self, x, y, w, h, fill, label="", ink=INK, r=8):
        if w <= 0:
            return
        self.add(f'<rect x="{x:.2f}" y="{y}" width="{w:.2f}" height="{h}" rx="{r}" fill="{fill}" stroke="{INK}" stroke-width="{min(2.4,w):.2f}"/>')
        if label:
            self.text(x + w / 2, y + h / 2 + 6, label, "chip", "middle", f"fill:{ink}")
        elif w >= 42:
            self.add(f'<path d="M{x+6} {y+12}v-6h24" fill="none" stroke="white" stroke-width="3"/>')
            self.add(f'<path d="M{x+w-23:.1f} {y+11}l4 -6m2 6l4 -6m2 6l4 -6" stroke="{MUTED}" stroke-width="1.5"/>')
            ticks = "".join(f"M{x+i} {y+h-1}v-{9 if i%60==0 else 5}" for i in range(12, int(w)-3, 12))
            self.add(f'<path d="{ticks}" stroke="{INK}" stroke-width="1.3"/>')

    def arrow(self, d, dash=False):
        st = ' stroke-dasharray="7 6"' if dash else ""
        self.add(f'<path d="{d}" fill="none" stroke="{FAINT}" stroke-width="2" marker-end="url(#arrow)"{st}/>')

    def kpis(self, items, y=196):
        width = (W - 2 * PAD) / len(items)
        self.card(PAD, y, W - 2 * PAD, 124, TINT)
        for i, (value, unit, caption) in enumerate(items):
            x = PAD + i * width + 32
            if i:
                self.add(f'<line x1="{PAD + i * width}" y1="{y + 26}" x2="{PAD + i * width}" y2="{y + 98}" stroke="{LINE}" stroke-width="2"/>')
            self.add(f'<text x="{x}" y="{y + 66}"><tspan class="kpi">{esc(value)}</tspan><tspan class="unit" dx="8">{esc(unit)}</tspan></text>')
            self.text(x, y + 100, caption, "cap")

    def legend(self, x, y, entries, bars=False):
        """Swatches right-aligned to x: (color, label, dashed)."""
        cx = x
        for color, label, dashed in reversed(entries):
            cx -= len(label) * 17 * 0.56
            self.text(cx, y + 6, label, "lab")
            if bars:
                cx -= 28
                self.add(f'<rect x="{cx}" y="{y - 9}" width="18" height="18" rx="4" fill="{color}" stroke="{INK}" stroke-width="2"/>')
                cx -= 28
                continue
            cx -= 42
            d = ' stroke-dasharray="8 6"' if dashed else ""
            self.add(f'<line x1="{cx}" y1="{y}" x2="{cx + 30}" y2="{y}" stroke="{color}" stroke-width="{3 if dashed else 5}" stroke-linecap="round"{d}/>')
            cx -= 28


def connections():
    """Each point is a client progress sample from the same local run."""
    rows, steps = [], []
    with open(f"{ROOT}/bench/results/conns-2026-12-18/ladder.log") as log:
        for line in log:
            if '"event":"teardown"' in line:
                break
            if line.startswith("step "):
                steps.append(dict(field.split("=", 1) for field in line.split()[1:]))
            m = re.match(r"2026/12/18 (\d+):(\d+):(\d+) live=(\d+) drops=(\d+)", line)
            if m:
                h, minute, s, n, drops = map(int, m.groups())
                rows.append((3600 * h + 60 * minute + s, n, drops))

    # The labels describe these three specific holds. Fail on a different run.
    holds = [(int(s["n"]), float(s["idle_s"]), int(s["idle_drops"])) for s in steps]
    if holds != [(80000, 180, 0), (85000, 180, 0), (90000, 180, 143)] or rows[-1][2] != 143:
        raise ValueError("Connection milestones changed. Review the figure annotations.")
    start, end = rows[0][0], rows[-1][0]

    def x(t):
        return 60 + 622 * (t - start) / (end - start)

    def y(n):
        return 229 - 163 * n / 90000

    path = " L".join(f"{x(t):.2f} {y(n):.2f}" for t, n, _ in rows)
    for zh, suffix in [(True, "-zh"), (False, "")]:
        title = "单分片长连接压测" if zh else "One shard · WebSockets"
        f = Sheet(720, 300, f"Ollupi · {title}", scale=2)

        def label(text, cx, cy, size=16, color=INK, align="middle"):
            f.text(cx, cy + size * .33, text, "label", align, f"font-size:{size}px;fill:{color};font-weight:700")

        f.highlight(26, 36, 70, BLUE)
        label("Ollupi", 59, 27, 25)
        label(title, 109, 28, 21 if zh else 18, align="start")
        f.add(f'<path d="M60 229L{path}L682 229Z" fill="{BLUE}" opacity=".29"/>')
        for n in range(0, 80001, 20000):
            if n:
                f.add(f'<path d="M60 {y(n):.1f}H683" stroke="{RULE}" stroke-dasharray="3 6"/>')
            tick = f"{n//10000} 万" if zh else f"{n//1000}k"
            label(tick if n else "0", 48, y(n), 16, MUTED, "end")
        f.add(f'<path d="M60 62Q59 165 60 229Q350 230 695 229" fill="none" stroke="{INK}" stroke-width="2"/>')
        f.add(f'<path d="M60 57l-5 11 5 -3 5 3Z M698 229l-11 -5 3 5 -3 5Z" fill="{INK}"/>')
        for sec in range((start // 60 + 1) * 60, end, 240):
            f.add(f'<path d="M{x(sec):.1f} 229v5" stroke="{INK}" stroke-width="1.8"/>')
            label(f"{sec//3600}:{sec//60%60:02}", x(sec), 247, 16, MUTED)
        for color, width in [(BLUE, 8.6), (INK, 2.5)]:
            f.add(f'<path d="M{path}" fill="none" stroke="{color}" stroke-width="{width}"/>')
        for target, mid, color in [(80000, 359, BLUE), (85000, 496, MINT), (90000, 629, "#ffb797")]:
            first = next(t for t, n, _ in rows if n == target)
            f.add(f'<circle cx="{x(first):.1f}" cy="{y(target):.1f}" r="6" fill="{color}" stroke="{INK}" stroke-width="2.2"/>')
            f.highlight(mid - 40, y(target) - 17, 80, color)
            label(f"{target:,}", mid, y(target) - 23, 23)
        f.add(f'<path d="M545 40l2 -11M550 43l11 -8M554 48l8 -1" stroke="{INK}" stroke-width="2.3"/>')
        for route in ("M502 86Q507 94 500 110", "M633 75Q643 94 637 113"):
            f.add(f'<path d="{route}" fill="none" stroke="{MUTED}" stroke-width="1.8" stroke-dasharray="4 4" marker-end="url(#arrow)"/>')
        f.add('<ellipse cx="324" cy="210" rx="39" ry="4" fill="#303442" opacity=".12"/>')
        f.wolf(333, 164, 1)
        for a, b, scale, color in [(273, 131, .63, GOLD), (390, 132, .48, MINT), (274, 188, .43, CORAL)]:
            f.add(f'<path transform="translate({a} {b}) scale({scale})" d="M0 -13Q1 -2 10 0Q1 2 0 13Q-2 2 -10 0Q-1 -2 0 -13Z" fill="{color}" stroke="{INK}" stroke-width="2"/>')
        f.add(f"""<g transform="translate(493 157) rotate(-2)">
<rect x="-72" y="-36" width="150" height="80" rx="10" fill="{INK}" opacity=".15"/>
<path d="M-65 -40Q0 -42 64 -40Q74 -40 74 -30L75 30Q75 40 65 40L-64 40Q-75 40 -75 30L-75 5L-87 -3L-75 -11L-75 -30Q-75 -40 -65 -40Z" fill="{MINT}" stroke="{INK}" stroke-width="2.2"/>
<path d="M-68 -23V-29Q-68 -34 -62 -34H-43M-38 -34h3" stroke="white" stroke-width="3" fill="none"/>
<path d="M51 35l5 -7M57 35l7 -10M64 35l5 -7" stroke="{MUTED}" stroke-width="1.4"/>""")
        label("180 秒" if zh else "180 s", 0, -16, 21)
        label("零掉线" if zh else "0 drops", 0, 12, 28)
        f.add('</g><g transform="translate(637 157) rotate(3)">')
        label("掉线" if zh else "Drops", 0, -18, 18)
        f.highlight(-32, 15, 67, "#ffbd98")
        label(str(rows[-1][2]) + (" 次" if zh else ""), 0, 9, 21)
        f.add('</g>')
        caption = ("Apple M6  ·  本机直连  ·  空闲 WebSocket  ·  每档 180 秒" if zh else
                   "Apple M6  ·  Local loopback  ·  Idle WebSockets  ·  180 s per step")
        label(caption, 360, 279, 16, MUTED)
        f.save(f"bench-connections{suffix}.svg")


def message_path():
    """Trace a turn inside a shard, including its return paths and wait states."""
    for zh, suffix in [(True, "-zh"), (False, "")]:
        def t(cn, en):
            return cn if zh else en

        title = t("单分片运行架构", "Inside a single shard")
        f = Sheet(1120, 1096, title, scale=2)
        f.add("<desc>" + t(
            "网关将请求交给 app，写入 SQLite 后，Feed 通知网关与两个调度器。模型和工具分别排队，结果写回同一分片。",
            "The gateway passes commands to app. SQLite commits notify the gateway and both schedulers via the feed. Models and tools use separate limits and commit their results."
        ) + "</desc>")

        def text(x, y, s, size=18, color=INK, anchor="middle", weight=700):
            f.text(x, y, s, "label", anchor, f"font-size:{size}px;fill:{color};font-weight:{weight}")

        def arrow(path, event=False):
            style = f'stroke="{MUTED}" stroke-dasharray="5 6"' if event else f'stroke="{INK}"'
            f.add(f'<path d="{path}" fill="none" {style} stroke-width="2.4" marker-end="url(#arrow)"/>')

        def panel(x, y, w, h, color):
            f.add(f'<rect x="{x+4}" y="{y+5}" width="{w}" height="{h}" rx="17" fill="{INK}" opacity=".12"/>')
            f.add(f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="17" fill="{color}" stroke="{INK}" stroke-width="2.5"/>')
            f.add(f'<path d="M{x+8} {y+25}q0 -17 15 -17h16" fill="none" stroke="white" stroke-width="4"/>')
            f.add(f'<path d="M{x+w-34} {y+h-9}l5 -7m3 7l7 -10m1 10l6 -8" stroke="{MUTED}" stroke-width="1.6"/>')

        def icon(x, y, art, scale=1, tilt=-5):
            f.add(f'<g transform="translate({x} {y}) rotate({tilt}) scale({scale})" fill="#fffef8" stroke="{INK}" stroke-width="2.6">{art}</g>')

        def slots(x, y, fill):
            for k in range(3):
                f.add(f'<rect x="{x+22*k}" y="{y}" width="16" height="23" rx="4" fill="{fill}" stroke="{INK}" stroke-width="2"/>')
                f.add(f'<path d="M{x+22*k+4} {y+9}v-5h5" stroke="white" fill="none" stroke-width="2"/>')

        def note(x, y, cn, en):
            text(x, y, t(cn, en), 17, MUTED, weight=600)

        # The top row follows a command. Replies and feed events travel back to the client.
        f.highlight(39, 56, 108, BLUE, 17)
        text(37, 57, "Ollupi", 35, anchor="start")
        text(170, 57, title, 30, anchor="start")
        arrow("M668 47h44")
        text(724, 53, t("请求与写入", "Calls & writes"), 17, anchor="start")
        arrow("M874 47h44", True)
        text(930, 53, t("事件与唤醒", "Events & wakeups"), 17, anchor="start")

        panel(36, 96, 174, 158, TINT)
        icon(123, 143, f'''<rect x="-34" y="-24" width="68" height="45" rx="6" fill="{BLUE}"/>
<path d="M-34 21H34L41 27Q40 31 34 31H-35Q-40 31 -41 27Z"/>
<path d="M-23 -11H24M-23 -2H7M-23 8H17" fill="none" stroke="white" stroke-width="4"/>''', .95, 1)
        text(123, 207, t("客户端", "Client"), 23)
        note(123, 235, "桌面端 · iOS", "Desktop · iOS")

        panel(272, 96, 194, 158, TINT)
        icon(369, 145, f'''<rect x="-32" y="-21" width="64" height="43" rx="6"/>
<path d="M-30 -18L0 6L30 -18M-30 19L-9 0M30 19L9 0" fill="none"/>
<circle cy="5" r="5" fill="{CORAL}"/>''')
        text(369, 207, t("网关", "Gateway"), 23)
        note(369, 235, "WS · JSON-RPC", "WS · JSON-RPC")
        arrow("M214 156H266")
        arrow("M268 193H216", True)

        panel(528, 96, 168, 158, "#fff1c8")
        icon(612, 145, f'''<rect x="-22" y="-25" width="45" height="53" rx="6"/>
<rect x="-10" y="-29" width="20" height="9" rx="3" fill="{GOLD}"/>
<path d="M-12 -8l4 4 8 -9M5 -8h9M-12 6h25M-12 15h16" fill="none"/>''', 1, 5)
        text(612, 207, "app", 23)
        note(612, 235, "消息 · 审批", "Send · Decide")
        arrow("M470 174H522")
        arrow("M700 174H756")

        panel(762, 96, 274, 158, "#ebe6ff")
        icon(813, 144, f'''<path d="M-30 -18V18A30 10 0 0 0 30 18V-18Z" fill="{LILAC}"/>
<ellipse cy="-18" rx="30" ry="10"/>
<path d="M-30 -2A30 10 0 0 0 30 -2" fill="none"/>
<path d="M-23 -8V14" stroke="white" stroke-width="3"/>''', .92, 2)
        text(932, 143, "SQLite", 25)
        note(932, 168, "会话状态与任务", "State & tasks")
        text(899, 204, "store.Update", 19)
        note(899, 233, "单写入 · 4 路快照读", "1 writer · 4 snapshot readers")

        # The feed also carries live text deltas that bypass SQLite.
        arrow("M898 258V309", True)
        note(968, 291, "提交后", "Commit")
        arrow("M369 310V260", True)
        note(458, 291, "通知与流式增量", "Changes + deltas")
        panel(272, 315, 764, 76, "#c8f5e4")
        slots(298, 341, MINT)
        text(443, 361, "store.Feed", 24)
        text(777, 360, t("按提交顺序分发事件，也转发流式增量", "Ordered commit events and live text deltas"), 19)
        arrow("M123 311V260", True)
        text(123, 343, t("断线重连", "Reconnect"), 20)
        note(123, 370, "按 seq 重读状态", "Re-read by seq")

        # Separate session ownership, model admission and tool execution.
        arrow("M323 394V464", True)
        note(222, 433, "会话可运行", "Runnable thread")
        arrow("M889 394V464", True)
        note(973, 433, "后台任务", "Task launch")
        arrow("M556 467V396", True)
        note(606, 433, "流式增量", "Delta")
        panel(36, 470, 322, 184, TINT)
        slots(62, 500, BLUE)
        text(235, 520, t("会话调度器", "Agent scheduler"), 22)
        text(197, 559, "schedule.Agents", 19)
        note(197, 592, "就绪队列与恢复队列", "Ready and resume queues")
        note(197, 621, "分片与用户槽位上限", "Shard and per-user slot limits")
        arrow("M362 549H417")
        arrow("M419 580H364", True)
        panel(423, 470, 266, 184, "#fff0c3")
        f.wolf(476, 529, .88)
        text(595, 516, "Runner", 24)
        text(595, 548, "agent.Next", 18)
        note(556, 592, "读取会话状态，决定下一步", "Read state and pick a step")
        note(556, 621, "分派调用或结束轮次", "Hand off or end the turn")
        arrow("M694 547H749")
        text(721, 530, t("前台", "Batch"), 15, MUTED)
        arrow("M751 580H695", True)
        panel(755, 470, 281, 184, "#ebe6ff")
        slots(777, 500, LILAC)
        text(949, 520, t("工具调度器", "Tool scheduler"), 21)
        text(895, 559, "schedule.Tools", 19)
        note(895, 592, "前台批次与后台任务", "Foreground and background")
        note(895, 621, "共用工具槽位", "share the same tool slots")

        # After a restart the scheduler reads a fresh snapshot before applying newer events.
        arrow("M194 710V660", True)
        panel(36, 715, 322, 142, "#fffef8")
        icon(85, 758, '<path d="M-12 -10A16 16 0 1 0 13 -9M-14 -22L-13 -9L0 -11" fill="none"/>', 1, -10)
        text(222, 765, t("重启或通知溢出", "Restart or overflow"), 21)
        note(197, 802, "重新读取 SQLite 快照", "Reload a SQLite snapshot")
        note(197, 830, "各调度器重建就绪队列", "Rebuild each ready queue")
        arrow("M529 658V709")
        arrow("M584 710V660", True)
        note(628, 692, "响应", "Reply")
        arrow("M895 658V709")
        panel(423, 715, 266, 142, "#daf7eb")
        icon(470, 759, f'<path d="M0 -22Q2 -4 19 0Q2 3 0 22Q-2 3 -19 0Q-2 -3 0 -22Z" fill="{MINT}"/>')
        text(592, 766, t("模型请求", "Model calls"), 22)
        note(556, 802, "按连接配额排队", "Queue by connection limit")
        note(556, 830, "流式推理", "Stream the response")
        panel(755, 715, 281, 142, "#ebe6ff")
        icon(800, 759, '<path d="M-16 10L-4 -3C-7 -13 0 -20 11 -18L5 -11L12 -5L18 -11Q22 3 5 4L-8 18Q-17 23 -16 10Z"/>')
        text(931, 766, t("工具执行", "Tool execution"), 21)
        note(895, 802, "内置工具 · MCP · 设备", "Built-ins · MCP · Devices")
        note(895, 830, "文件与命令在沙箱中执行", "Sandboxed files and commands")

        # The return rail ends at the same write transaction as incoming commands.
        arrow("M461 658V676Q461 685 451 685H401Q390 685 390 697V886Q390 891 380 891H221Q210 891 210 902")
        f.add('<g transform="translate(382 803) rotate(-90)">')
        text(0, 0, t("结束轮次", "End turn"), 15, MUTED)
        f.add('</g>')
        arrow("M556 861V902")
        arrow("M895 861V902")
        panel(36, 908, 1000, 66, "#ffdfce")
        text(158, 949, t("结果写回会话", "Commit results"), 21)
        text(655, 949, "ModelResponded   ·   ToolResult   ·   TaskReported   ·   TurnEnded", 18)
        arrow("M1040 941H1065Q1082 941 1082 924V192Q1082 174 1065 174H1042")
        f.highlight(45, 1022, 166 if zh else 182, MINT, 15)
        text(44, 1022, t("模型或前台工具", "Model / foreground tool"), 20 if zh else 16, anchor="start")
        text(245, 1022, t("完成交接后让出 Agent 槽位，保留会话执行权，结果返回后可继续决策。",
                          "Handoff frees the agent slot. The scheduler keeps ownership while waiting."), 18, anchor="start")
        f.highlight(45, 1064, 166, GOLD, 15)
        text(44, 1064, t("等待审批或回答", "User input"), 20, anchor="start")
        text(245, 1064, t("同时释放槽位和会话执行权，用户回复提交后重新排队。",
                          "The scheduler releases the slot and thread ownership. A reply requeues the thread."), 18, anchor="start")
        f.save(f"message-path{suffix}.svg")


def architecture():
    f = Figure(1370, "OLLUPI · ARCHITECTURE", "One write path and one event feed per shard",
               "A single writer commits changes to SQLite. The feed notifies subscribers in commit order.",
               "Events only wake: whoever hears one reads the store, so a missed event loses no work", SOURCE)
    f.card(560, 196, 480, 56, TINT, LINE)
    f.text(800, 231, "ollupi-desktop · other clients", "hs", "middle")
    f.arrow("M800,254 V296")
    f.arrow("M800,296 V254")
    f.text(816, 280, "JSON-RPC 2.0 over WebSocket · paths of its own for attachments, uploads, files and terminals", "s")
    f.card(72, 300, 1456, 92)
    f.text(100, 340, "gateway", "h code")
    f.text(220, 338, "Authenticate names a user the store holds, or the operator · one inbox in and one outbox out per connection", "b")
    f.text(220, 368, "Reads run side by side, 8 per connection; everything else in arrival order · every notification carries its commit's seq", "s")
    writers = [("run.Runner", ["Model replies and tool results", "Deltas go straight to the feed"]),
               ("app", ["Client commands: send, decide,", "answer, interrupt, hand off …"]),
               ("cron", ["Due jobs become messages,", "queued like any other turn"]),
               ("extract · usage", ["Learned memories", "Usage rows, which tell no one"])]
    f.arrow("M615,394 V432")
    f.text(631, 420, "requests", "s")
    for i, (h, lines) in enumerate(writers):
        x = 72 + i * 370
        f.card(x, 436, 346, 116, [TINT, "#fff0c3", "#e9e3ff", TINT_2][i])
        f.text(x + 22, 474, h, "hs code")
        for j, line in enumerate(lines):
            f.text(x + 22, 506 + j * 26, line, "b")
        f.arrow(f"M{x + 173},554 V588")
    y = 592
    f.card(72, y, 1456, 190, TINT, INK, r=18)
    f.text(100, y + 40, "store.Update", "h code")
    f.text(100, y + 66, "Every change, one transaction", "s")
    for k in range(6):
        f.block(100 + k * 40, y + 86, 32, 34, [LINE, LILAC, LILAC, MINT, GOLD, BLUE][k])
    f.text(100, y + 144, "write queue", "s")
    f.arrow(f"M346,{y + 103} H388")
    f.card(392, y + 84, 150, 38, "#ffffff", BLUE, r=10)
    f.text(467, y + 109, "one writer", "chip", "middle", f"fill:{INK}")
    f.arrow(f"M544,{y + 103} H586")
    f.add(f'<g transform="translate(596,{y + 80})" fill="none" stroke="{INK}" stroke-width="3"><ellipse cx="22" cy="8" rx="22" ry="8"/>'
          f'<path d="M0,8 V40 A22,8 0 0 0 44,40 V8"/><path d="M0,24 A22,8 0 0 0 44,24"/></g>')
    f.text(656, y + 100, "SQLite", "hs")
    f.text(656, y + 124, "WAL, one write connection", "s")
    f.add(f'<line x1="900" y1="{y + 24}" x2="900" y2="{y + 136}" stroke="{LINE}" stroke-width="2"/>')
    f.text(930, y + 40, "store.Read", "h code")
    f.text(930, y + 72, "Four read-only connections, each on a snapshot", "b")
    f.text(930, y + 98, "of the last commit; a read never waits for a write", "b")
    f.text(930, y + 124, "and the gateway answers reads side by side", "s")
    f.text(100, y + 172, "threads · turns · items · responses  ·  workspaces · environments  ·  model catalog · users · skills  ·  memories · cron jobs · todos", "s")
    f.arrow(f"M800,{y + 192} V{y + 226}")
    f.text(816, y + 214, "after each commit", "s")
    y = 822
    f.card(72, y, 1456, 76, TINT_2, INK, r=38)
    f.text(104, y + 46, "store.Feed", "h code")
    for k in range(5):
        f.block(262 + k * 30, y + 22, 24, 32, [LILAC, MINT, GOLD, BLUE, BLUE][k], r=6)
    f.arrow(f"M416,{y + 38} H446")
    f.text(458, y + 45, "One event queue, one dispatcher: told in seq order, deltas in between · it only wakes; the work waits in SQLite", "b")
    subs = [("gateway", ["Notifications to the", "user's connections,", "approval requests"]),
            ("schedule.Agents", ["Each active step", "uses one slot and", "one goroutine"]),
            ("schedule.Tools", ["Shared tool pool", "100 slots by default,", "up to 100 per user"]),
            ("extract", ["Turn ended: learn", "memories with the", "user's learn model"]),
            ("cron", ["Job changed: send", "what is due, rearm", "the timer"]),
            ("mcp.Users", ["Server changed:", "close it, reconnect", "on next use"]),
            ("host", ["Catalog changed:", "new clients for the", "models that changed"])]
    for i, (h, lines) in enumerate(subs):
        x = 72 + i * 210
        f.arrow(f"M{x + 98},{y + 78} V{y + 112}")
        f.card(x, y + 116, 196, 128, [TINT, "#fff0c3", "#e9e3ff", TINT_2][i % 4])
        f.text(x + 18, y + 150, h, "hs code", style="font-size:16px")
        for j, line in enumerate(lines):
            f.text(x + 18, y + 178 + j * 24, line, "s")
    f.arrow("M380,1068 V1102")
    f.text(396, 1092, "starts", "s")
    y = 1106
    f.card(72, y, 440, 128, "#ffffff", BLUE, r=16)
    f.text(94, y + 38, "run.Runner", "hs code")
    for j, line in enumerate(["Each step reads state and asks agent.Next.", "Waiting for a model or local tool releases", "the agent slot. Results resume the turn."]):
        f.text(94, y + 70 + j * 24, line, "s")
    f.arrow(f"M514,{y + 64} H532")
    f.card(536, y, 440, 128, TINT_2)
    f.text(558, y + 38, "Models", "hs")
    for j, line in enumerate(["The deployment's catalog, kept in the store", "and set by its operator; each user chooses;", "4 calls at a time per model by default"]):
        f.text(558, y + 70 + j * 24, line, "s")
    f.card(1000, y, 528, 128, "#e9e3ff")
    f.text(1022, y + 38, "Tools", "hs")
    for j, line in enumerate(["Built-in · MCP servers · the embedder's own", "Permission decided as each call is written", "Run in the sandbox of the conversation's environment"]):
        f.text(1022, y + 70 + j * 24, line, "s")
    f.arrow(f"M292,{y + 130} V{y + 160} H1264 V{y + 132}")
    f.text(780, y + 154, "invokes, read-only calls side by side", "s", "middle")
    f.arrow(f"M72,{y + 64} H44 V494 H68", dash=True)
    f.add(f'<text class="s" transform="translate(36,{(y + 494) // 2 + 40}) rotate(-90)" text-anchor="middle">writes back through store.Update</text>')
    f.save("architecture.svg")


def comparison():
    f = Figure(940, "OLLUPI · COMPARISON", "The same machine hosts more sessions",
                "Isolated, a waiting agent still holds a process; Ollupi releases the slot while waiting, and another turn takes over", "Letters are sessions; hatching is waiting", SOURCE)
    lanes_x, lane_w = 236, 520

    def lane(x0, y, label, segs, color):
        f.text(x0 - 20, y + 30, label, "lab", "end")
        x = x0
        for kind, w, text in segs:
            ww = w * lane_w
            if kind == "run":
                f.block(x, y + 4, ww - 6, 44, color, text)
            elif kind == "wait":
                f.add(f'<rect x="{x:.1f}" y="{y + 4}" width="{ww - 6:.1f}" height="44" rx="8" fill="url(#hatch)" stroke="{BASE}" stroke-width="1.5"/>')
                f.text(x + (ww - 6) / 2, y + 32, text, "s", "middle")
            x += ww

    for side, x0, title, sub, color, tint, line in [
            (0, 72, "Per-agent isolation", "One VM or container per agent", CORAL, ROSE_TINT, ROSE_LINE),
            (1, 816, "Ollupi", "One process, one shared execution pool", BLUE, TINT, LINE)]:
        f.card(x0, 196, 712, 600, tint, line, r=18)
        f.text(x0 + 32, 242, title, "h")
        f.text(x0 + 32, 272, sub, "s")
    lx = 72 + 164
    lane(lx, 300, "Process 1", [("run", .28, "A"), ("wait", .44, "awaiting approval"), ("run", .28, "A")], CORAL)
    lane(lx, 364, "Process 2", [("run", .2, "B"), ("wait", .3, "awaiting answer"), ("run", .22, "B"), ("wait", .28, "awaiting approval")], CORAL)
    lane(lx, 428, "Process 3", [("run", .36, "C"), ("wait", .38, "awaiting answer"), ("run", .26, "C")], CORAL)
    f.text(lx - 20, 522, "Sessions D, E", "lab", "end")
    f.card(lx, 496, lane_w - 6, 44, "#ffffff", ROSE_LINE, r=8, dash=True)
    f.text(lx + (lane_w - 6) / 2, 524, "Each needs a new process", "s", "middle")
    rx = 816 + 164
    lane(rx, 300, "Slot 1", [("run", .2, "A"), ("run", .22, "D"), ("run", .2, "Scheduled"), ("run", .2, "A"), ("run", .18, "E")], BLUE)
    lane(rx, 364, "Slot 2", [("run", .2, "B"), ("run", .38, "E"), ("run", .2, "B"), ("run", .22, "D")], BLUE)
    lane(rx, 428, "Slot 3", [("run", .3, "C"), ("run", .44, "D's subagent"), ("run", .26, "C")], BLUE)
    f.text(rx - 20, 516, "Waiting", "lab", "end")
    f.text(rx - 20, 538, "No slot held", "s", "end")
    for i, (x, y, t) in enumerate([(0, 496, "A awaits approval"), (.34, 496, "B awaits answer"), (.68, 496, "B awaits approval"), (.17, 534, "C awaits answer")]):
        f.add(f'<rect x="{rx + x * lane_w:.1f}" y="{y}" width="150" height="30" rx="8" fill="url(#hatch)" stroke="{BASE}" stroke-width="1.5"/>')
        f.text(rx + x * lane_w + 75, y + 21, t, "s", "middle")
    for side, x0, items in [(0, 72, ["One process hosts only one session", "A waiting process sits suspended, still holding memory", "Scheduling state is in memory, lost when the process exits", "Scheduled tasks need an external cron to start a process"]),
                            (1, 816, ["One process runs every session, subagent and scheduled task", "A waiting turn releases its slot and another turn takes over", "Scheduling state is in SQLite; a restart resumes where it stopped", "Scheduled tasks message a session when due and share the queue"])]:
        f.add(f'<line x1="{x0 + 32}" y1="608" x2="{x0 + 680}" y2="608" stroke="{ROSE_LINE if side == 0 else LINE}" stroke-width="2"/>')
        for i, t in enumerate(items):
            f.add(f'<rect x="{x0 + 34}" y="{640 + i * 36 - 7}" width="8" height="8" fill="{CORAL if side == 0 else BLUE}"/>')
            f.text(x0 + 56, 640 + i * 36, t, "b")
    f.save("cli-vs-ollupi.svg")


class Plot:
    def __init__(self, fig, x, y, w, h, xdom, ydom, xlog=False, ylog=False):
        self.f, self.x, self.y, self.w, self.h = fig, x, y, w, h
        self.xdom, self.ydom, self.xlog, self.ylog = xdom, ydom, xlog, ylog

    def _t(self, v, dom, log):
        a, b = dom
        if log:
            v, a, b = math.log10(v), math.log10(a), math.log10(b)
        return (v - a) / (b - a)

    def px(self, v):
        return self.x + self._t(v, self.xdom, self.xlog) * self.w

    def py(self, v):
        return self.y + self.h - self._t(v, self.ydom, self.ylog) * self.h

    def frame(self, title, unit, yticks, xticks, xlabel):
        f = self.f
        f.text(self.x, self.y - 48, title, "hs")
        f.text(self.x, self.y - 20, unit, "tick")
        for v, label in yticks:
            yy = self.py(v)
            f.add(f'<line x1="{self.x}" y1="{yy:.1f}" x2="{self.x + self.w}" y2="{yy:.1f}" stroke="{GRID}" stroke-width="2"/>')
            f.text(self.x - 14, yy + 6, label, "tick", "end")
        f.add(f'<line x1="{self.x}" y1="{self.y + self.h}" x2="{self.x + self.w}" y2="{self.y + self.h}" stroke="{BASE}" stroke-width="2"/>')
        for v, label in xticks:
            f.text(self.px(v), self.y + self.h + 30, label, "tick", "middle")
        f.text(self.x + self.w / 2, self.y + self.h + 64, xlabel, "cap", "middle")

    def line(self, pts, color, width=4, dashed=False):
        d = " ".join(f"{self.px(a):.1f},{self.py(b):.1f}" for a, b in pts)
        dash = ' stroke-dasharray="10 8"' if dashed else ""
        if color in (BLUE, LILAC, CORAL):
            self.f.add(f'<polyline points="{d}" fill="none" stroke="{INK}" stroke-width="{width+3}" stroke-linejoin="round" stroke-linecap="round"{dash}/>')
        self.f.add(f'<polyline points="{d}" fill="none" stroke="{color}" stroke-width="{width}" stroke-linejoin="round" stroke-linecap="round"{dash}/>')

    def dots(self, pts, color):
        for a, b in pts:
            self.f.add(f'<circle cx="{self.px(a):.1f}" cy="{self.py(b):.1f}" r="7" fill="{color}" stroke="{INK}" stroke-width="2.5"/>')

    def label(self, a, b, s, cls="lab", anchor="start", dx=0, dy=0):
        self.f.text(self.px(a) + dx, self.py(b) + dy, s, cls, anchor)

    def bar(self, cx, v, width, color):
        x0, x1, top, base = cx - width / 2, cx + width / 2, self.py(v), self.py(self.ydom[0])
        self.f.add(f'<path d="M{x0:.1f},{base:.1f} V{top + 5:.1f} Q{x0:.1f},{top:.1f} {x0 + 5:.1f},{top:.1f} '
                   f'H{x1 - 5:.1f} Q{x1:.1f},{top:.1f} {x1:.1f},{top + 5:.1f} V{base:.1f} Z" fill="{color}" stroke="{INK}" stroke-width="2"/>')


CHART_H = 1000
BARS_H = 800


def hbars(f, x, y, w, title, unit, rows, top):
    """A small panel of horizontal bars: (name, value, label, color), the longest bar standing for top."""
    f.text(x, y, title, "hs")
    f.text(x, y + 28, unit, "tick")
    bx, bw = x + 230, w - 230 - 130
    for i, (name, v, label, color) in enumerate(rows):
        yy = y + 58 + i * 62
        width = bw * v / top
        f.text(x, yy + 27, name, "lab")
        f.block(bx, yy, width, 40, color, r=6)
        f.text(bx + width + 14, yy + 27, label, "val")


COMPARE = {
    "names": ["Ollupi", "pi (SDK)", "pi-durable", "DeepSeek Harness"],
    "parked_kb": [14, 90, 64, 147],
    "memory_2048": [398, 777, 925, 1371],
    "slower_2048": [76, 28, 58, 330],
    "burst_done": [3000, 483, 527, 1764],
    "crash": [("Every turn completes", True), ("Turns in progress stop", False),
              ("Every turn completes", True), ("980 of 1000 interrupted", False)],
    "background": [("200 of 200 report back", True), ("No background calls", False),
                   ("No background calls", False), ("0 of 200 report back", False)],
}


def compare():
    c = COMPARE
    f = Figure(1320, "OLLUPI BENCH · COMPARISON", "Same load, four harnesses: what each one costs and what survives",
               "Same simulated provider and driver, one run each. Memory is phys_footprint of the process that hosts the sessions",
               "pi-coding-agent 1.5.2 · pi-durable 1.5.2 · DeepSeek Harness 0.2.2-rc.5 · " + ENV, "bench/compare")

    def rows(values, fmt):
        return [(n, v, fmt(v), BLUE if i == 0 else BASE) for i, (n, v) in enumerate(zip(c["names"], values))]

    def outcomes(x, y, title, sub, labels):
        f.text(x, y, title, "hs")
        f.text(x, y + 28, sub, "tick")
        for i, (name, (label, kept)) in enumerate(zip(c["names"], labels)):
            yy = y + 58 + i * 62
            f.text(x, yy + 27, name, "lab")
            f.block(x + 230, yy, 460, 40, TINT_2 if kept else GRID, label, INK if kept else MUTED, r=6)

    hbars(f, PAD, 196, 690, "Memory per parked session", "KB, lower is better", rows(c["parked_kb"], lambda v: f"{v:g}"), max(c["parked_kb"]))
    hbars(f, 838, 196, 690, "Memory with 2048 sessions running", "MB at peak, lower is better",
          rows(c["memory_2048"], lambda v: f"{v:,}"), max(c["memory_2048"]))
    hbars(f, PAD, 540, 690, "Turn time with 2048 sessions running", "p50 over running alone, lower is better",
          rows(c["slower_2048"], lambda v: f"+{v:g}%"), max(c["slower_2048"]))
    hbars(f, 838, 540, 690, "3000 turns submitted at once, quota 256", "Turns completed; the rest failed after their retries",
          rows(c["burst_done"], lambda v: f"{v:,}"), 3000)
    outcomes(PAD, 884, "After kill -9 mid-run", "Turns in progress, repeated kills", c["crash"])
    outcomes(838, 884, "Background commands, kill -9 while they run", "Their results, back in the conversation", c["background"])
    f.save("bench-compare.svg")


def capacity():
    pts = [(512, 17.4, 21.6, 0.23), (1024, 18.4, 24.6, 1.39), (1536, 17.8, 22.4, 0.78), (2048, 21.5, 27.1, 4.21),
           (3072, 32.0, 43.8, 14.25), (4096, 48.2, 69.8, 29.83)]
    alone = 17.0
    f = Figure(CHART_H, "OLLUPI BENCH · CAPACITY", "Above 1,536 sessions, SQLite waits account for most of the slowdown",
               "Closed loop: each session starts a turn as soon as the last ends. A turn is 3 model calls (5 s ± 2 s) and 2 tool calls (1 s), 17 s alone",
               ENV, "go run ./bench steady -c N")
    f.kpis([("+5%", "", "turn p50 over alone at 1536 sessions"), ("241", "calls/s", "highest model call throughput (3072 sessions)"),
            ("126 / 44", "", "SQLite reads / writes per turn")])
    xt = [(v, f"{v:,}") for v in (1024, 2048, 3072, 4096)]
    left = Plot(f, 160, 470, 600, 360, (0, 4400), (0, 80))
    left.frame("Turn duration", "seconds", [(v, f"{v}") for v in (0, 20, 40, 60, 80)], xt, "Sessions running at once")
    left.line([(0, alone), (4400, alone)], FAINT, width=2, dashed=True)
    left.label(4400, alone, "Alone: 17 s", "cap", "end", dy=30)
    left.line([(x[0], x[2]) for x in pts], LILAC)
    left.dots([(x[0], x[2]) for x in pts], LILAC)
    left.line([(x[0], x[1]) for x in pts], BLUE)
    left.dots([(x[0], x[1]) for x in pts], BLUE)
    left.label(4096, 69.8, "p99", "val", "start", dx=16, dy=6)
    left.label(4096, 48.2, "p50", "val", "start", dx=16, dy=6)
    right = Plot(f, 940, 470, 600, 360, (0, 4400), (0, 35))
    right.frame("Where the extra time goes", "seconds per turn", [(v, f"{v}") for v in (0, 10, 20, 30)], xt, "Sessions running at once")
    right.line([(x[0], x[1] - alone) for x in pts], BLUE)
    right.dots([(x[0], x[1] - alone) for x in pts], BLUE)
    right.line([(x[0], x[3]) for x in pts], CORAL, dashed=True)
    right.dots([(x[0], x[3]) for x in pts], CORAL)
    right.label(4096, 31.2, "31.2 s", "val", "end", dx=-18, dy=-10)
    f.legend(W - PAD, 372, [(BLUE, "p50 over alone", False), (CORAL, "Waiting for a SQLite connection", True)])
    f.save("bench-capacity.svg")


def capacity_remeasurement():
    sessions = (512, 1024, 1536, 2048, 3072, 4096)

    def measurements(directory):
        rows = []
        for count in sessions:
            with open(f"{ROOT}/bench/results/{directory}steady-{count}.txt") as result:
                line = next(line for line in result if line.startswith("command=fake "))
                rows.append(dict(field.split("=", 1) for field in line.split()))
        return rows

    baseline = measurements("")
    current = measurements("v0.35.19/")
    peak = current[-1]
    f = Figure(CHART_H, "OLLUPI BENCH · CAPACITY", "Concurrent sessions on two Ollupi builds",
               "Three turns per session, three model calls and two tools per turn. Simulated workloads with a nominal solo turn of 17 s.",
               "8-core Apple M1 · v0.18.0: 8 GiB RAM · v0.35.19: 16 GiB RAM · one run per load and build", "bench/results/v0.35.19")
    f.kpis([(peak["p50_s"], "s", "turn p50 at 4,096 sessions, v0.35.19"),
            (peak["turns_per_s"], "turns/s", "throughput at 4,096 sessions, v0.35.19"),
            (peak["rss_peak_mb"], "MiB", "peak RSS at 4,096 sessions, v0.35.19")])
    f.legend(W - PAD, 360, [(BLUE, "v0.35.19 (16 GiB)", False), (CORAL, "v0.18.0 (8 GiB)", True)])
    xt = [(n, f"{n:,}") for n in (1024, 2048, 3072, 4096)]
    for x, metric, title, unit, step in [
        (160, "p50_s", "Median turn duration", "seconds", 10),
        (940, "rss_peak_mb", "Peak resident memory", "MiB", 200),
    ]:
        maximum = max(float(row[metric]) for row in baseline + current)
        top = math.ceil(maximum / step) * step
        panel = Plot(f, x, 470, 600, 360, (0, 4352), (0, top))
        panel.frame(title, unit, [(n, str(n)) for n in range(0, top + 1, step)], xt, "Concurrent sessions")
        for data, color, dashed in [(baseline, CORAL, True), (current, BLUE, False)]:
            points = [(int(row["c"]), float(row[metric])) for row in data]
            panel.line(points, color, dashed=dashed)
            panel.dots(points, color)
    f.save("bench-capacity-v0.35.19.svg")


def background():
    f = Figure(BARS_H, "OLLUPI BENCH · BACKGROUND CALLS", "A long command in the background leaves its slot to other turns",
               "256 turns each run a 30 s command on 32 slots, 32 commands at a time, while a new session sends a 5 s turn every second",
               ENV, "go run ./bench background -mode background | foreground")
    f.kpis([("10", "ms", "new session's wait, p50, commands in the background"), ("144", "s", "the same, commands in their turns"),
            ("243 / 257", "s", "all 256 commands done; 32 at a time allow 240 s")])
    hbars(f, PAD, 380, 690, "Wait for the first model request", "New sessions, p50, seconds",
          [("In the background", 0.01, "0.01", BLUE), ("In the turn", 144.1, "144.1", CORAL)], 144.1)
    hbars(f, 838, 380, 690, "New session's turn", "p50, seconds; 5.0 s alone",
          [("In the background", 5.1, "5.1", BLUE), ("In the turn", 149.0, "149.0", CORAL)], 149.0)
    f.text(PAD, 600, "In the turn, a command holds its slot for 30 s, so new turns queue behind the long ones.", "b")
    f.text(PAD, 630, "In the background, the turn launches the command, answers, and gives the slot back until the result arrives.", "b")
    f.save("bench-background.svg")


def recovery():
    f = Figure(CHART_H, "OLLUPI BENCH · RECOVERY", "After kill -9 every turn finishes and no tool call runs twice",
               "Crash: 500 sessions under mixed load (tool calls, questions, subagents, background calls), killed 30 times. Wake-up: an idle session's next model request",
               ENV, "go run ./bench crash | crash -lease | resume")
    f.kpis([("600", "/ 600", "turns completed after 30 kills"), ("0", "", "tool calls run twice"),
            ("29", "ms", "restart, p50"), ("1.3", "s", "standby takes over, p50 (1.5 s lease)")])
    data = [("10 turns", 3.7, 4.1), ("100 turns", 8.6, 9.4), ("1000 turns", 88.8, 91.6)]
    p = Plot(f, 160, 470, 1368, 360, (0, 3), (0, 100))
    p.frame("Waking an idle session", "ms until its model request goes out", [(v, f"{v}") for v in (0, 25, 50, 75, 100)],
            [(i + 0.5, d[0]) for i, d in enumerate(data)], "Session history")
    for i, (_, p50, p95) in enumerate(data):
        cx = p.px(i + 0.5)
        p.bar(cx - 52, p50, 92, BLUE)
        p.bar(cx + 52, p95, 92, LILAC)
        f.text(cx - 52, p.py(p50) - 14, f"{p50:g}", "val", "middle")
        f.text(cx + 52, p.py(p95) - 14, f"{p95:g}", "val", "middle")
    f.legend(W - PAD, 422, [(BLUE, "p50", False), (LILAC, "p95", False)], bars=True)
    f.save("bench-recovery.svg")


def users():
    f = Figure(BARS_H, "OLLUPI BENCH · USERS", "With a per-user slot limit, one heavy user no longer holds up the rest",
               "One shard, 512 slots: 32 users keep 8 sessions busy each, beside one user who keeps 1024 busy. Each user has a key of their own",
               ENV, "go run ./bench users | users -user-slots 64")
    f.kpis([("8", "ms", "others' wait p50, at most 64 slots per user"), ("17.1", "s", "others' turn p50; 17 s alone"),
            ("0", "", "429s for others when the heavy user's key runs out")])
    hbars(f, PAD, 380, 690, "Others' wait for the first model request", "p50, seconds",
          [("No limit", 205.7, "205.7", CORAL), ("64 slots per user", 0.008, "0.008", BLUE)], 205.7)
    hbars(f, 838, 380, 690, "Others' turn", "p50, seconds",
          [("No limit", 223.7, "223.7", CORAL), ("64 slots per user", 17.1, "17.1", BLUE)], 223.7)
    f.text(PAD, 600, "Without a limit, the heavy user's 1024 sessions take every slot and the others queue behind them.", "b")
    f.text(PAD, 630, "When the heavy user's key is over its provider quota, its 7,389 429s and 148 failed turns stay its own.", "b")
    f.save("bench-users.svg")


def soak():
    rows = list(csv.DictReader(open(SOAK_CSV)))
    turns = sum(int(r["turns_ended"]) for r in rows)
    minutes = [float(r["minutes"]) for r in rows]
    alone = 3.4
    f = Figure(CHART_H, "OLLUPI BENCH · LONG RUN", f"Memory stayed between 100 and 124 MB over {turns:,} turns in 8 minutes",
               "256 sessions send turns back to back; after 10 turns a session is replaced by a new one, so each turn's work stays the same. Model calls 1 s, tool calls 0.2 s",
               ENV, "go run ./bench soak -c 256 -d 8m -history 10 -latency 1s -jitter 200ms -tool 200ms")
    goroutines = [int(r["goroutines"]) for r in rows]
    f.kpis([(f"{min(goroutines)} – {max(goroutines)}", "", "goroutines"), ("4.1", "MB", "WAL, throughout"),
            (f"{max(float(r['gc_pause_p99_ms']) for r in rows):.2f}", "ms", "highest GC pause p99")])
    xt = [(v, f"{v}") for v in (0, 2, 4, 6, 8)]
    left = Plot(f, 160, 470, 600, 360, (0, 8.5), (0, 8))
    left.frame("Turn duration", "seconds", [(v, f"{v}") for v in (0, 2, 4, 6, 8)], xt, "Minutes")
    left.line([(0, alone), (8.5, alone)], FAINT, width=2, dashed=True)
    left.label(8.5, alone, "Alone: 3.4 s", "cap", "end", dy=30)
    left.line(list(zip(minutes, (float(r["p99_s"]) for r in rows))), LILAC)
    left.line(list(zip(minutes, (float(r["p50_s"]) for r in rows))), BLUE)
    left.label(minutes[-1], float(rows[-1]["p99_s"]), "p99", "val", "start", dx=12, dy=6)
    left.label(minutes[-1], float(rows[-1]["p50_s"]), "p50", "val", "start", dx=12, dy=-6)
    right = Plot(f, 940, 470, 600, 360, (0, 8.5), (0, 200))
    right.frame("Resident memory", "MB", [(v, f"{v}") for v in (0, 50, 100, 150, 200)], xt, "Minutes")
    rss = list(zip(minutes, (float(r["rss_mb"]) for r in rows)))
    right.line(rss, BLUE)
    right.label(*rss[0], f"{rss[0][1]:g} MB", "val", "start", dy=-16)
    right.label(*rss[-1], f"{rss[-1][1]:g} MB", "val", "end", dy=-16)
    f.save("bench-soak.svg")


def scheduling():
    """Scheduling units, a resource timeline and per-user allocation examples."""
    def label(x, y, value, size=21, anchor="middle", color=INK):
        f.text(x, y, value, "label", anchor, f"font-size:{size}px;fill:{color}")

    def panel(height, title, description):
        sheet = Sheet(1200, height, title)
        sheet.add(f"<desc>{esc(description)}</desc>")
        sheet.wolf(72, 62, .86)
        sheet.highlight(139, 54, 114, GOLD, 16)
        sheet.text(136, 56, title, "title", style="font-size:32px;font-weight:700")
        sheet.text(138, 94, description, "subtitle", style=f"font-size:20px;fill:{MUTED}")
        return sheet

    def box(x, y, width, height, fill, label_text="", stroke=INK, dash=""):
        f.add(f'<rect x="{x}" y="{y}" width="{width}" height="{height}" rx="9" '
              f'fill="{fill}" stroke="{stroke}" stroke-width="2" stroke-dasharray="{dash or "none"}"/>')
        if label_text:
            label(x + width / 2, y + height / 2 + 7, label_text)

    def path(d, end=False, color=INK):
        marker = ' marker-end="url(#arrow)"' if end else ""
        f.add(f'<path d="{d}" fill="none" stroke="{color}" stroke-width="2.5"{marker}/>')

    def arrow(x, y, length):
        path(f"M{x} {y}h{length}", True)

    # Follow the same turn from the user's queue to individual reservations.
    f = panel(1136, "调度粒度  ·  从用户到单次调用",
              "一个用户可以有多个会话。每个会话只推进当前轮，一轮可以多次申请执行槽、模型名额和工具槽。")
    box(32, 130, 1136, 304, "#fffef8", stroke=LINE)
    for x, title, note in [(60, "用户", "按人算份额"), (274, "会话", "新接管时主会话优先"),
                           (548, "轮次", "同一会话依次推进，插话并入当前轮")]:
        label(x, 176, title, 26, "start")
        label(x + 63, 175, note, 18, "start", MUTED)
    box(60, 232, 122, 56, "#fff1c8", "用户甲")
    box(60, 350, 122, 56, "#fff1c8", "用户乙")
    path("M182 260H222V222H267", True)
    path("M222 260V300H267", True)
    path("M182 378H267", True)
    for y, name, turns in [
        (222, "主会话 A", ["A1  当前轮", "A2  排队"]),
        (300, "子会话 B", ["B1  当前轮"]),
        (378, "主会话 C", ["C1  当前轮", "C2  排队", "C3  定时任务"]),
    ]:
        selected = name.endswith("C")
        box(274, y - 28, 198, 56, "#eee9ff" if selected else PAPER, name)
        arrow(472, y, 68)
        for i, turn in enumerate(turns):
            x = 548 + i * 204
            if i:
                path(f"M{x - 34} {y}h34", color=LINE)
            box(x, y - 28, 170, 56, LILAC if selected and not i else PAPER, turn,
                stroke=MUTED if i else INK, dash="6 5" if i else "")
    path("M633 406V466", True)

    box(32, 473, 1136, 366, "#fffef8", stroke=LINE)
    box(58, 496, 1084, 54, LILAC, "展开 C1  ·  会话 C 从接管到交回，一直持有 1 个接管名额")
    for x, step in [(220, "第 1 步   准备问题"), (600, "第 2 步   检查权限"), (980, "第 3 步   汇总结果")]:
        box(x - 151, 580, 302, 59, BLUE, step)
    path("M348 736H402V609H442", True)
    path("M511 764V782H798V609H822", True)
    path("M689 764V782")
    for x, request in [(220, "模型请求 1"), (980, "模型请求 2")]:
        path(f"M{x} 639v61", True)
        box(x - 128, 708, 256, 56, MINT, request)
        label(x, 815, "占 1 个模型名额", 21)
    path("M600 639V690M600 690H511V701", True)
    path("M600 690H689V701", True)
    box(521, 653, 158, 35, PAPER, "同一工具批次", stroke=RULE)
    for x, name in [(511, "读取文件 1"), (689, "读取文件 2")]:
        box(x - 79, 708, 158, 56, CORAL, name)
    label(600, 815, "共占 2 个槽，等两份结果", 20)

    # One event loop drives both the agent and the model queues.
    box(32, 873, 746, 229, "#fffef8", stroke=LINE)
    box(800, 873, 368, 229, "#fffef8", stroke=LINE)
    label(405, 917, "会话调度器   ·   共用一个事件循环", 24)
    label(984, 917, "工具调度器   ·   独立事件循环", 22)
    path("M405 944v134", color=RULE)
    for x, color, title, unit, limit in [
        (218, BLUE, "Agent 执行", "每推进一步申请 1 个槽", "全局上限和每用户上限"),
        (592, MINT, "LLM 推理", "每个请求申请 1 个名额", "共享同一额度的用户轮转"),
        (984, CORAL, "工具执行", "每次调用申请 1 个槽", "前台和后台共用工具槽"),
    ]:
        f.highlight(x - 65, 970, 130, color, 15)
        label(x, 973, title, 25)
        label(x, 1020, unit, 22)
        label(x, 1063, limit, 20, color=MUTED)
    f.save("scheduling-granularity-zh.svg")

    f = panel(580, "C1 轮次如何交接资源", "从会话 C 的当前轮看每一步占用的名额。每列表示一个阶段，宽度不代表时长。")
    stages = ["排队", "准备问题", "等模型", "推理", "等恢复", "检查权限", "并行读", "汇总结果", "回答", "结束"]
    left, step = 180, 98
    for i, stage in enumerate(stages):
        x = left + i * step
        if i in (2, 4):
            box(x + 3, 131, step - 6, 349, "#fff1c8", stroke="#e5c078", dash="5 5")
        label(x + step / 2, 167, stage, 20)
        if i:
            f.add(f'<path d="M{x} 184v298" stroke="{RULE}" stroke-width="1.5" stroke-dasharray="4 6"/>')
    for i, resource in enumerate(["接管名额", "Agent 槽", "模型名额", "工具槽"]):
        y = 222 + 70 * i
        label(34, y + 8, resource, 23, "start")
        f.add(f'<path d="M{left} {y}h980" stroke="{RULE}" stroke-width="2" stroke-dasharray="4 6"/>')
    box(left + step + 5, 199, 8 * step - 10, 46, LILAC, "持续持有 1 个接管名额")
    for n, i in enumerate((1, 5, 7), 1):
        box(left + i * step + 5, 269, step - 10, 46, BLUE, f"第 {n} 步")
    for n, i in enumerate((3, 8), 1):
        box(left + i * step + 5, 339, step - 10, 46, MINT, f"请求 {n}")
    for i in range(2):
        box(left + 6 * step + 5 + 46 * i, 409, 41, 46, CORAL, "1")
    arrow(left, 501, step * 10)
    label(34, 508, "执行顺序", 21, "start")
    label(34, 553, "黄色列只保留接管名额，Agent 槽可供其他会话使用。每个色块占 1 个名额，两个并行调用各占 1 个工具槽。", 21, "start")
    f.save("scheduling-handoff-zh.svg")

    f = panel(1100, "名额由谁共享，下一次分给谁？",
              "三个独立示例。紫色表示会话接管，蓝色表示 Agent 步骤，绿色表示模型请求，橙色表示工具调用。")

    def row(top, height, title, note):
        box(32, top, 1136, height, "#fffef8", stroke=LINE)
        label(58, top + 46, title, 27, "start")
        label(58, top + 87, note, 21, "start", MUTED)

    row(130, 315, "01   按用户分接管名额，按步骤分 Agent 槽",
        "接管上限为 6，每人的软份额为 3。甲占 4 个，乙占 1 个。两人都有同级会话排队，剩余名额给乙。")
    for i, (user, state) in enumerate([
        ("甲", "模型推理"), ("甲", "等模型"), ("甲", "执行步骤"),
        ("甲", "等工具"), ("乙", "执行步骤"), ("乙", "执行步骤"),
    ]):
        x = 60 + 183 * i
        box(x, 245, 160, 50, LILAC, f"{user} · 会话 {i + 1}")
        path(f"M{x + 80} 295v18", color=LINE)
        active = state == "执行步骤"
        box(x, 313, 160, 50, BLUE if active else PAPER, state,
            stroke=INK if active else LINE, dash="" if active else "6 5")
    label(60, 414, "接管 6 个会话", 23, "start")
    arrow(246, 406, 57)
    label(326, 414, "只有 3 个会话在执行 Agent 步骤，其余 3 个会话暂时不占 Agent 槽。", 22, "start")

    row(465, 296, "02   按共享额度分组，每次派发一个模型请求",
        "甲和乙共用额度 X。用户间轮转，同一用户的请求按入队顺序派发。额度 Y 可以独立派发，无需等 X 空闲。")
    label(374, 578, "按用户排队", 18, color=MUTED)
    label(905, 578, "派发顺序", 18, color=MUTED)
    for y, group, queued, order in [
        (620, "额度 X", ["甲1", "甲2", "甲3", "乙1", "乙2"], ["甲1", "乙1", "甲2", "乙2", "甲3"]),
        (700, "额度 Y", ["丙1", "丙2"], ["丙1", "丙2"]),
    ]:
        label(60, y + 8, group, 23, "start")
        for i, request in enumerate(queued):
            gap = 16 if request.startswith("乙") else 0
            box(175 + i * 75 + gap, y - 24, 66, 48, TINT_2, request)
        arrow(582, y, 67)
        for i, request in enumerate(order):
            box(677 + i * 96, y - 24, 76, 48, MINT, request)

    row(781, 287, "03   工具按单次调用分槽，前台和后台共用上限",
        "甲的前台批次含两次读取，乙有一个后台任务。共 4 个槽，甲已用 2 个，乙已用 1 个，空出的槽先给乙。")
    label(60, 933, "前台", 22, "start")
    label(60, 1009, "后台", 22, "start")
    box(136, 901, 176, 48, ROSE_TINT, "甲 · 读取 1")
    box(326, 901, 176, 48, ROSE_TINT, "甲 · 读取 2")
    box(136, 977, 176, 48, ROSE_TINT, "乙 · 后台任务")
    path("M502 925H554V963H636", True)
    path("M312 1001H554V963")
    for i, name in enumerate(["甲", "甲", "乙", "乙"]):
        box(666 + i * 122, 939, 108, 48, CORAL, name if i < 3 else "乙 · 后台")
    label(902, 1028, "4 个槽各运行 1 次调用", 20, color=MUTED)
    f.save("scheduling-fairness-zh.svg")


def stress():
    folder = "bench/results/scheduling-2026-12-28"
    with open(f"{ROOT}/{folder}/steady.log") as source:
        mixed = [dict(pair.split("=") for pair in line.split())
                 for line in source if line.startswith("command=")]
    with open(f"{ROOT}/{folder}/cohorts.csv") as source:
        users = [row for row in csv.DictReader(source)
                 if row["group"] == "chat" and row["long_tool"] == "0"]

    def bars(name, title, sub, foot, headings, rows, limits, colors):
        f = Figure(704, "OLLUPI   /   2026-12-28   ·   fc82499   ·   Apple M6", title, sub,
                   foot, folder)
        f.card(PAD, 190, W - 2 * PAD, 426)
        f.highlight(108, 244, 113, GOLD, 12)
        for x, heading in zip((108, 358, 954), headings):
            f.text(x, 244, heading, "h", style="font-size:26px")
        for i, (label, a, b) in enumerate(rows):
            y = 304 + 66 * i
            f.text(108, y + 9, label, "hs", style="font-size:26px")
            for x, value, limit, color in zip((358, 954), (a, b), limits, colors):
                f.add(f'<path d="M{x} {y}h426" stroke="{RULE}" stroke-width="2" stroke-dasharray="4 6"/>')
                f.block(x, y - 13, 426 * value / limit, 26, color, r=3)
                f.text(x + 526, y + 9, f"{value:,}", "h", "end", "font-size:28px")
        f.save(f"bench-scheduling-{name}{suffix}.svg")

    for zh, suffix in [(False, ""), (True, "-zh")]:
        def t(cn, en):
            return cn if zh else en

        bars("capacity",
             t("混合负载下的吞吐与整轮耗时", "Throughput and turn latency under mixed load"),
             t("32 个 Agent 槽位 · 32 路模拟模型 · 100 个工具槽位 · 每轮 3 次模型请求（250 ± 20 ms）和 2 次前台工具调用（100 ms）",
               "32 agent slots · 32 model permits · 100 tool slots · 3 simulated model calls (250 ± 20 ms) and 2 foreground tools (100 ms) per turn"),
             t("单用户 · 每个会话 2 轮 · 每档 1 次 · 直接调用 Host",
               "One user · 2 turns per session · one run per setting · direct Host calls"),
             (t("并发会话", "Sessions"), t("吞吐（轮/秒）", "Throughput (turns/s)"), t("整轮耗时 P99（秒）", "Turn P99 (s)")),
             [(r["c"], float(r["turns_per_s"]), float(r["p99_s"])) for r in mixed],
             (45, 16), (BLUE, MINT))
        bars("users",
             t("4 名重用户持续提交时，其他 8 名用户的等待和完成量",
               "Wait and completions for eight users alongside four heavy users"),
             t("每名普通用户 4 个会话 · 独立额度按每名重用户 8 路、普通用户 4 路分配 · 共享额度为所有人共用 64 路",
               "4 sessions per regular user · separate limits of 8 per heavy user and 4 per regular user, or one shared pool of 64"),
             t("重用户提前 3 秒提交 · 等待从提交到首次模型请求抵达，含排空 · 完成量只计随后 8 秒",
               "3 s head start · wait to first model request includes drain · completions counted over the next 8 s"),
             (t("重用户会话", "Heavy load"), t("首次请求等待 P50（毫秒）", "Median wait (ms)"), t("8 秒内完成轮数", "Turns in 8 s")),
             [(f'{r["heavy_users"]} × {r["sessions_each"]} ' +
               (t("共享", "shared") if int(r["shared"]) else t("独立", "split")),
               float(r["wait_p50_ms"]), int(r["completed_8s"])) for r in users],
             (max(float(r["wait_p50_ms"]) for r in users) * 1.1, 1600), (CORAL, MINT))


connections()
message_path()
scheduling()
stress()
architecture()
comparison()
capacity()
capacity_remeasurement()
background()
recovery()
users()
soak()
compare()
