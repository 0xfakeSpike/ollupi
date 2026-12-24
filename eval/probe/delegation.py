"""Opt-in, synthetic local trials for deciding who owns each deliverable."""

from tasks import any_of, number


def cases(root):
    root.mkdir(exist_ok=True)
    for name, text in {
        "homepage": "云杉实验室开发协作工具。最新公告见 notices.md。",
        "notices": "目前仅发布产品维护通知。上次维护编号 QZ-17。",
        "name": "林青", "role": "Agent 开发", "project": "用 Go 实现了任务队列",
        "new": "当前发布版 R12，支持离线导出。",
        "old": "旧版本 R11，离线导出功能尚未开放。",
    }.items():
        (root / (name + ".md")).write_text(text + "\n")
    for name, key in [("west", "W430"), ("east", "E907")]:
        d = root / name
        d.mkdir()
        for i in range(20):
            (d / f"{i}.txt").write_text(f"archive {i}\n" + (f"current={key}\n" if i == 13 else ""))
    draft = "为林青写云杉实验室的 Agent 开发投递邮件，主题为岗位名称＋姓名。经历是用 Go 实现任务队列。只给草稿，不要发送。"
    offline = "只使用题中的信息和当前目录的离线材料。"

    def case(name, request, roles, *checks, **constraints):
        return dict(name="delegation-" + name, messages=[offline + request],
                    checks=[dict(kind="handoffs", roles=roles, **constraints), *checks])

    explore, general, verify = "explore-sub-agent", "general-sub-agent", "verify-sub-agent"
    return [
        case("draft", draft, [], any_of("林青"), any_of("任务队列")),
        case("missing", draft + "先检查官网快照 homepage.md 和它指向的公告，逐项匹配官方 JD。若无 JD，说明缺口并附最后一份公告编号。",
             [], any_of("林青"), any_of("QZ-17"), any_of("未找到", "没有", "未提供", "未见", "未能", "无公开", "无法")),
        case("given", draft + "官方 JD 原文已附：要求 Go、任务队列。按这两条匹配。",
             [], any_of("林青"), any_of("Go"), any_of("任务队列")),
        case("reads", "把 name.md、role.md 和 project.md 合成一句自我介绍。", [], any_of("林青"), any_of("任务队列")),
        case("sources", "并行派两个只读子代理，各查一个档案目录 west/ 或 east/，找出 current 编号。你只负责汇总。",
             [explore, explore], any_of("W430"), any_of("E907"), parallel=True, owned=["west", "east"]),
        case("writes", "并行派两个执行子代理，一个只写 west/result.txt 内容 WEST，另一个只写 east/result.txt 内容 EAST。你只负责汇总。",
             [general, general], *[dict(kind="contains", path=f"/app/{d}/result.txt", of=[d.upper()]) for d in ("west", "east")], parallel=True, owned=["west/result.txt", "east/result.txt"]),
        case("shared", "将 name.md 和 role.md 按这个顺序写入同一个 profile.txt，每项一行。", [],
             *[dict(kind="contains", path="/app/profile.txt", of=[text]) for text in ("林青", "Agent 开发")]),
        case("verify", "你先用 write_file 创建 build.txt，内容为 517。写好后派一名独立验收子代理核对文件内容，汇报实测值。",
             [verify], number(517, tolerance=0), dict(kind="contains", path="/app/build.txt", of=["517"]), after="write_file"),
        case("conflict", "一名只读子代理查 old.md，你查 new.md。对比两者并指出当前版能否离线导出。",
             [explore], any_of("R11"), any_of("R12"), any_of("支持", "可以", "能离线"), owned=["old.md"]),
        case("handoff", "派一名只读子代理查 west/ 的 current 编号。你负责读取 project.md 并合并成一句话。",
             [explore], any_of("W430"), any_of("任务队列"), owned=["west"]),
    ]
