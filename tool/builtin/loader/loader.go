package loader

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

type Provider struct{}

type loadArgs struct {
	Names []string `json:"names,omitempty" jsonschema:"Exact tool names. Already visible names are allowed."`
	Query string   `json:"query,omitempty" jsonschema:"Short intent or keywords in English or Chinese, instead of names."`
}

func (loadArgs) Constrain(s *jsonschema.Schema) {
	s.MinProperties, s.MaxProperties = jsonschema.Ptr(1), jsonschema.Ptr(1)
	s.Properties["query"].MinLength = jsonschema.Ptr(1)
	names := s.Properties["names"]
	names.MinItems = jsonschema.Ptr(1)
	names.Items.Pattern = `^\S+$`
}

func (Provider) Name() (string, string) {
	return agent.LoaderProvider, "Loads the tools named in DEFERRED TOOLS."
}

func (Provider) Tools(context.Context) ([]kit.Spec, error) {
	return []kit.Spec{{
		Name:         agent.LoadToolsTool,
		Annotations:  tool.Annotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
		Description:  "Supply exactly one of names (exact list) or query (intent, up to 4 matches). Wait for tool definitions before use.",
		InputSchema:  kit.InputSchema[loadArgs](),
		ArgumentHint: `Use either {"names":["tool_name"]} or {"query":"intent"}.`,
	}}, nil
}

func (Provider) Invoke(_ context.Context, c tool.Call) (kit.Result, error) {
	args, _ := kit.DecodeArguments[loadArgs](c.Arguments)
	q := strings.TrimSpace(strings.ToLower(args.Query))
	if (q == "") == (len(args.Names) == 0) {
		return kit.Result{}, fmt.Errorf("supply names or query, exactly one")
	}
	if q != "" {
		if reason := agent.VerificationRestriction(agent.Name(c.Role), q); reason != "" {
			return kit.Result{}, fmt.Errorf("%s: %s", agent.LoadToolsTool, reason)
		}
		args.Names = search(c, q)
		if len(args.Names) == 0 {
			visible := c
			visible.Deferred, visible.Offered, visible.DeferredInfo = c.Offered, nil, nil
			if offered := search(visible, q); len(offered) == 1 {
				return kit.Result{}, fmt.Errorf("%s is already available; call it directly", offered[0])
			}
			return kit.Result{}, fmt.Errorf("no deferred tools matched; check the current tools or try different keywords")
		}
	}
	loaded := make([]string, 0, len(args.Names))
	for _, name := range args.Names {
		if reason := agent.VerificationRestriction(agent.Name(c.Role), name); reason != "" {
			return kit.Result{}, fmt.Errorf("%s: %s", agent.LoadToolsTool, reason)
		}
		// Exact requests may mix tools already offered with deferred peers.
		// Both lists come from the current policy-filtered menu.
		if !slices.Contains(c.Deferred, name) && !slices.Contains(c.Offered, name) {
			return kit.Result{}, fmt.Errorf("%s: %q is unavailable. Choose a name from the current tools or DEFERRED TOOLS.", agent.LoadToolsTool, name)
		}
		if !slices.Contains(loaded, name) {
			loaded = append(loaded, name)
		}
	}
	return kit.Result{Output: map[string]any{"loaded": loaded}}, nil
}

// Route an action within its subject before ranking individual words. A
// request to list reminders should not make the creation tool the best hit.
type route struct{ terms, name string }
type family struct {
	subject  string
	actions  []route
	fallback string
}

var families = []family{
	{"定时 提醒 计划任务 reminder reminders scheduled schedule cron", []route{
		{"列出 查看 列表 查询 有哪些 所有 list show upcoming", "list_scheduled_jobs"},
		{"暂停 恢复 重启 继续 pause resume unpause", "pause_scheduled_job"},
		{"取消 删除 移除 cancel remove delete", "delete_scheduled_job"},
	}, "create_scheduled_job"},
	{"技能 skill skills", []route{
		{"资源 附件 模板 resource resources file files", "read_skill_resource"},
		{"激活 使用 加载 activate load use", "activate_skill"},
	}, "list_skills"},
	{"待办 待做 todo todos", []route{
		{"添加 新建 创建 增加 create new add", "add_todo"},
		{"更新 修改 完成 标记 update change complete", "update_todo"},
	}, "list_todos"},
	{"会话 对话 conversation conversations", []route{
		{"新建 创建 启动 start create", "start_conversation"},
		{"发送 发消息 回复 send reply", "send_message"},
		{"切换模型 设置模型 model", "set_conversation_model"},
		{"轨迹 详情 调用 失败 出错 卡住 trace errors stuck", "read_conversation_trace"},
		{"历史 上一次 上次 查找 搜索 history find search", "find_conversations"},
		{"读取 阅读 消息 内容 read messages", "read_conversation"},
		{"列出 列表 查看 状态 list status", "list_conversations"},
	}, "find_conversations"},
	{"工作区 workspace workspaces", []route{
		{"说明 readme", "read_workspace_readme"},
	}, "list_workspaces"},
	{"记忆 偏好 历史决定 memory memories preference preferences", nil, "memory_search"},
	{"浏览器 browser", []route{
		{"上传 upload", "browser_upload"},
		{"滚动 scroll", "browser_scroll"},
		{"后退 back", "browser_back"},
		{"输入 填写 type", "browser_type"},
		{"按键 key", "browser_press_key"},
		{"粘贴 paste", "browser_paste"},
		{"截图 screenshot", "browser_screenshot"},
		{"快照 snapshot", "browser_snapshot"},
		{"点击 click", "browser_click"},
		{"导航 navigate", "browser_navigate"},
		{"新建 打开 open", "browser_open"},
	}, "browser_tabs"},
	{"网页 联网 上网 互联网 网络搜索 web internet", []route{
		{"打开 读取 抓取 获取网页 下载 fetch open read", "web_fetch"},
	}, "web_search"},
}

var aliases = map[string]string{
	"web_search":              "最新资料 查资料 查找资料",
	"web_fetch":               "打开网址 链接 url fetch",
	"update_plan":             "计划 规划 多步骤 分工 plan planning",
	"request_user_input":      "问用户 问我 提问 澄清 确认 选择 ask clarify clarification",
	"read_conversation_trace": "历史记录 读取历史消息",
	"find_conversations":      "搜索记录",
	"read_tool_output":        "截断 续读 输出 长结果 truncated output",
	"command_session":         "后台 长任务 进程 日志 命令 background stdin logs",
	"list_tool_providers":     "工具提供者 providers",
	"list_tools_for_provider": "列出工具 工具列表",
	"read_file":               "读取文件 读文件",
	"edit_file":               "编辑文件 修改文件",
	"write_file":              "写入文件 新建文件",
	"glob":                    "查找文件 文件列表 文件名",
	"grep":                    "搜索文件内容 搜索代码",
	"run_command":             "运行命令 执行命令",
	string(agent.GeneralSub):  "委派 实现功能 实施功能 调查 探索 调研 研究 研究代码 查一下代码 delegate implement explore investigate investigation research",
	string(agent.VerifySub):   "验收 验证 测试 复核 复测 独立检查 交叉检查 回归检查 检查实现 审核结果 审查 verify verifier verification acceptance regression qa test tests review",
	"browser_open":            "新标签页",
	"browser_tabs":            "标签页",
	"browser_snapshot":        "快照 页面结构",
	"browser_click":           "点击",
	"browser_navigate":        "导航",
	"browser_upload":          "上传",
	"browser_screenshot":      "截图",
	"browser_type":            "输入文字 填写",
	"browser_scroll":          "滚动",
	"browser_back":            "后退",
	"browser_paste":           "粘贴",
	"browser_press_key":       "按键",
}

// Match English terms as words (test must not match latest), and Chinese
// terms as substrings because queries often omit word boundaries.
type query struct {
	text  string
	words []string
}

func splitWords(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func (q query) matches(terms string) int {
	best := 0
	for term := range strings.FieldsSeq(terms) {
		if (term[0] >= 128 && strings.Contains(q.text, term)) || slices.Contains(q.words, term) {
			best = max(best, len([]rune(term)))
		}
	}
	return best
}

func search(c tool.Call, text string) []string {
	if len(text) > 512 {
		return nil
	}
	// Names and aliases never grant access. Do not fall through to unrelated
	// tools when the requested capability is already visible or unavailable.
	only := func(name string) []string {
		if slices.Contains(c.Deferred, name) {
			return []string{name}
		}
		return nil
	}
	if slices.Contains(c.Deferred, text) || slices.Contains(c.Offered, text) {
		return only(text)
	}
	q := query{text, splitWords(text)}
	if len(q.words) == 0 {
		return nil
	}
	if text == "子代理" || text == "subagent" || text == "sub-agent" {
		var roles []string
		for _, n := range []agent.Name{agent.GeneralSub, agent.VerifySub} {
			roles = append(roles, only(string(n))...)
		}
		return roles
	}
	switch strings.Join(q.words, " ") {
	case "list tools", "show tools", "列出工具", "工具列表":
		return append(only("list_tool_providers"), only("list_tools_for_provider")...)
	case "manage command", "manage commands":
		return only("command_session")
	case "search files", "find files", "list files":
		return only("glob")
	case "search file contents", "search code":
		return only("grep")
	case "check my work", "cross check":
		return only(string(agent.VerifySub))
	}
	for _, name := range c.Deferred {
		if slices.Equal(splitWords(strings.ToLower(name)), q.words) {
			return []string{name}
		}
	}
	if strings.Contains(text, "_") && !strings.ContainsAny(text, " \t\n") {
		return nil
	}
	for _, f := range families {
		if q.matches(f.subject) == 0 {
			continue
		}
		for _, a := range f.actions {
			if q.matches(a.terms) > 0 {
				if f.fallback == "find_conversations" && !slices.Contains(c.Deferred, a.name) && !slices.Contains(c.Offered, a.name) {
					switch a.name {
					case "list_conversations":
						return only("find_conversations")
					case "read_conversation":
						return only("read_conversation_trace")
					}
				}
				return only(a.name)
			}
		}
		return only(f.fallback)
	}
	// A specific alias is stronger than incidental words in other descriptions.
	// Resolve even unavailable aliases first so a hidden role cannot turn
	// "review code" into an unrelated command suggestion.
	strongest := 0
	for _, terms := range aliases {
		strongest = max(strongest, q.matches(terms))
	}
	if strongest > 0 {
		var names []string
		for _, name := range c.Deferred {
			if q.matches(aliases[name]) == strongest {
				names = append(names, name)
			}
		}
		return names[:min(4, len(names))]
	}
	type hit struct {
		name  string
		score int
	}
	var hits []hit
	for _, name := range c.Deferred {
		words := splitWords(strings.ToLower(name))
		desc := splitWords(strings.ToLower(c.DeferredInfo[name]))
		score := 0
		for _, w := range q.words {
			if len(w) < 2 {
				continue
			}
			if slices.Contains(words, w) {
				score += 8
			} else if slices.Contains(desc, w) {
				score++
			}
		}

		if score > 0 {
			hits = append(hits, hit{name, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	var names []string
	for _, h := range hits[:min(4, len(hits))] {
		if h.score*3 >= hits[0].score {
			names = append(names, h.name)
		}
	}
	return names
}
