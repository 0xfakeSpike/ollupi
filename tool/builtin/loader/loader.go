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
	names := s.Properties["names"]
	names.MinItems = jsonschema.Ptr(1)
	names.Items.MinLength = jsonschema.Ptr(1)
}

func (Provider) Name() (string, string) {
	return agent.LoaderProvider, "Loads the tools named in DEFERRED TOOLS."
}

func (Provider) Tools(context.Context) ([]kit.Spec, error) {
	return []kit.Spec{{
		Name:        agent.LoadToolsTool,
		Annotations: tool.Annotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
		Description: "Load authorized tools by names or search by query (top 4). Wait for definitions before calling.",
		InputSchema: kit.InputSchema[loadArgs](),
	}}, nil
}

func (Provider) Invoke(_ context.Context, c tool.Call) (kit.Result, error) {
	args, _ := kit.DecodeArguments[loadArgs](c.Arguments)
	q := strings.TrimSpace(strings.ToLower(args.Query))
	if (q == "") == (len(args.Names) == 0) {
		return kit.Result{}, fmt.Errorf("supply names or query, exactly one")
	}
	if q != "" {
		args.Names = search(c, q)
		if len(args.Names) == 0 {
			return kit.Result{}, fmt.Errorf("no deferred tools matched; check the current tools or try different keywords")
		}
	}
	loaded := make([]string, 0, len(args.Names))
	for _, name := range args.Names {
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

var aliases = map[string]string{
	"web_search":         "联网 搜索网页 网络搜索 搜索互联网 最新资料 上网 查询 资料 搜索 研究 查找 web search research",
	"web_fetch":          "读取网页 打开网址 网页 抓取 链接 下载 url fetch",
	"update_plan":        "计划 规划 多步骤 分工 plan",
	"request_user_input": "询问用户 提问 澄清 确认 选择 问题 ask clarify",
	"read_tool_output":   "截断 续读 输出 长结果 truncated output",
	"command_session":    "后台任务 长任务 进程 输入 停止 取消 日志 状态 继续 命令 background stdin stop status",
	"activate_skill":     "技能 激活 加载 使用技能", "list_skills": "技能目录 技能列表 查找技能",
	"read_skill_resource": "技能资源 模板 附件", "memory_search": "记忆 偏好 历史决定",
	"find_conversations": "历史会话 对话 记录", "read_conversation_trace": "会话详情 历史记录",
	"explore-sub-agent": "子代理 调查 探索", "general-sub-agent": "子代理 委派 执行", "verify-sub-agent": "子代理 验证 测试",
	"create_scheduled_job": "定时 提醒 计划任务 创建定时", "list_scheduled_jobs": "定时列表 查看定时",
	"pause_scheduled_job": "暂停定时", "delete_scheduled_job": "删除定时",
	"browser_open": "浏览器 新标签页", "browser_tabs": "浏览器 标签页", "browser_snapshot": "浏览器 快照 页面结构",
	"browser_click": "点击", "browser_navigate": "浏览器 导航 打开网页", "browser_upload": "上传", "browser_screenshot": "截图", "browser_type": "输入文字 填写",
	"browser_scroll": "滚动", "browser_back": "后退", "browser_paste": "粘贴", "browser_press_key": "按键",
}

func search(c tool.Call, q string) []string {
	type hit struct {
		name  string
		score int
	}
	var hits []hit
	if len(q) > 512 {
		return nil
	}
	words := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, name := range c.Deferred {
		n := strings.ToLower(name)
		if n == q {
			return []string{name}
		}
		desc := strings.ToLower(c.DeferredInfo[name])
		score := 0
		for _, w := range words {
			if len(w) < 2 {
				continue
			}
			if strings.Contains(n, w) {
				score += 8
			} else if strings.Contains(desc, w) {
				score++
			}
		}
		for _, term := range strings.Fields(aliases[name]) {
			if strings.Contains(q, term) {
				score += len([]rune(term)) * 3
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
