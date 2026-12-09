package rsi

import "testing"

func TestClassify(t *testing.T) {
	cases := []struct {
		text string
		want Class
	}{
		{"不对，应该是 pnpm，不是 npm", Correction},
		{"还是不行，测试没通过", Correction},
		{"still failing after the change", Correction},
		{"好的，谢谢", Acknowledgment},
		{"ok, thanks", Acknowledgment},
		{"为什么用 pnpm？", Question},
		{"what does this file do?", Question},
		{"帮我加一个导出 CSV 的功能", Other},
		{"", Other},
	}
	for _, c := range cases {
		if got := Classify(c.text); got != c.want {
			t.Errorf("Classify(%q) = %s, want %s", c.text, got, c.want)
		}
	}
}
