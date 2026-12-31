// Compare lexical and hybrid recall using only synthetic notes in a temporary DB.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/memoryindex"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/store/sqlite"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	ctx := context.Background()
	index, err := memoryindex.New(os.Getenv("OLLUPI_MEMORY_EMBEDDING_URL"), memoryindex.DefaultModel)
	check(err)
	if index == nil {
		panic("run examples/memory/demo.sh to start the local model")
	}
	dir, err := os.MkdirTemp("", "ollupi-memory-")
	check(err)
	defer os.RemoveAll(dir)
	st, err := sqlite.Open(dir)
	check(err)
	defer st.Close()
	now := time.Now().UTC()
	ws := memory.Local("demo")
	notes := []memory.Memory{
		{ID: "release", Place: ws, Topic: "交付语言", Kind: memory.Decision, Text: "面向海外客户的发布说明用英文。", AppliesTo: "海外客户的发布说明", Keywords: []string{"海外客户", "发布说明"}},
		{ID: "style", Place: memory.GlobalPlace, Origin: "demo", Topic: "视觉风格", Kind: memory.Preference, Text: "我喜欢简洁、克制、低饱和度的界面设计。"},
		{ID: "coffee", Place: memory.GlobalPlace, Origin: "demo", Topic: "饮品偏好", Kind: memory.Preference, Text: "我喝咖啡时不加糖。"},
		{ID: "train", Place: memory.GlobalPlace, Origin: "demo", Topic: "出行偏好", Kind: memory.Preference, Text: "长途旅行时我更喜欢坐高铁。"},
		{ID: "build", Place: ws, Topic: "项目测试", Kind: memory.Procedure, Text: "执行 Go 单元测试时要加 sqlite_fts5 标签。"},
	}
	check(st.Update(ctx, func(tx store.Tx) error {
		if err := tx.EnsureUser("demo", account.NewEnvironment("demo", "local", nil)); err != nil {
			return err
		}
		for i := range notes {
			m := &notes[i]
			m.User, m.Status, m.Created, m.Updated = "demo", memory.Active, now, now
			if err := tx.PutMemory(*m); err != nil {
				return err
			}
		}
		return nil
	}))
	fmt.Println("Ollupi · 本地混合召回  /  " + memoryindex.DefaultModel)
	for _, m := range notes {
		fmt.Printf("  %-8s %s\n", m.ID, m.Text)
	}
	check(index.Refresh(ctx, st))
	lookup := func(text string) ([]memory.Memory, memory.Semantic) {
		q := index.Query(ctx, text)
		var ms []memory.Memory
		var scores memory.Semantic
		check(st.Read(ctx, func(r store.Reader) (err error) {
			ms, scores, err = q.Read(r, "demo", memory.GlobalPlace, ws)
			return err
		}))
		return ms, scores
	}
	fmt.Println("\n只统计送入模型的记忆正文。括号内为余弦相似度，— 表示没有正文。")
	for _, text := range []string{
		"给海外客户写发布说明", "给国外买家写版本更新公告", "去外地出差坐火车还是飞机",
		"明早帮我点杯无糖拿铁", "页面太花哨了，优化一下", "怎么煮意大利面", "给国内客户写发布说明",
	} {
		started := time.Now()
		ms, scores := lookup(text)
		show := func(s memory.Semantic) string {
			var ids []string
			for _, m := range s.Recall(ms, 1000, text).Memories {
				if m.Text == "" {
					continue
				}
				id := m.ID
				if v, ok := s[id]; ok {
					id += fmt.Sprintf(" (%.3f)", v)
				}
				ids = append(ids, id)
			}
			if len(ids) == 0 {
				return "—"
			}
			return strings.Join(ids, ", ")
		}
		fmt.Printf("\n%s\n  关键词正文  %s\n  混合正文    %s   [%d ms]\n", text, show(nil), show(scores), time.Since(started).Milliseconds())
	}
	fmt.Println("  注意：国内与海外受众不同，召回这条记忆不代表适用。")
	const verify = "面向海外客户的发布说明用英文。"
	_, before := lookup(verify)
	if before["release"] == 0 {
		panic("embedding not available for the positive control")
	}
	check(st.Update(ctx, func(tx store.Tx) error { return tx.PutMemory(memory.Forget(notes[0], time.Now().UTC())) }))
	ms, after := lookup(verify)
	if after["release"] > 0 {
		panic("stale vector")
	}
	for _, m := range after.Search(ms, verify, 10) {
		if m.ID == "release" {
			panic("forgotten note returned")
		}
	}
	fmt.Println("\n遗忘 release 后立即重查，原文与向量均未命中。")
}
