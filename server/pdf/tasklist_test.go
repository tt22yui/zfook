package pdf

import (
	"bytes"
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

// 任务列表：AST 识别勾选状态（[x] / [X] / [ ]），PDF 正常渲染不 panic。
func TestRenderTaskList(t *testing.T) {
	md := "## 发布检查清单\n\n- [x] 已完成\n- [ ] 待办事项\n  - [ ] 嵌套子任务\n  - [X] 嵌套已完成\n\n正文结束\n"
	out, err := Render(md, Options{})
	if err != nil {
		t.Fatalf("Render task list: %v", err)
	}
	if !bytes.HasPrefix(out, []byte("%PDF-")) || !bytes.Contains(out[len(out)-64:], []byte("%%EOF")) {
		t.Fatalf("输出不是完整 PDF（len=%d）", len(out))
	}

	// 直接解析 AST 校验 checkbox 勾选状态与 taskCheckBoxOf 识别
	g := goldmark.New(goldmark.WithExtensions(extension.TaskList))
	doc := g.Parser().Parse(text.NewReader([]byte(md)))
	var list *ast.List
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		if l, ok := n.(*ast.List); ok {
			list = l
			break
		}
	}
	if list == nil || list.FirstChild() == nil {
		t.Fatal("未找到任务列表节点")
	}
	first := list.FirstChild()
	cb, ok := taskCheckBoxOf(first)
	if !ok || !cb.IsChecked {
		t.Fatalf("第一项应为已勾选任务，ok=%v cb=%+v", ok, cb)
	}
	second := first.NextSibling()
	cb2, ok2 := taskCheckBoxOf(second)
	if !ok2 || cb2.IsChecked {
		t.Fatalf("第二项应为未勾选任务，ok=%v cb=%+v", ok2, cb2)
	}
	// 普通列表项不应被识别成任务项
	plainDoc := g.Parser().Parse(text.NewReader([]byte("- 普通条目\n")))
	plainList := plainDoc.FirstChild().(*ast.List)
	if _, isTask := taskCheckBoxOf(plainList.FirstChild()); isTask {
		t.Fatal("普通列表项被误判为任务项")
	}
}

// 任务项文字不会把 "[ ]" 字面量带进 PDF 文本内容（由 checkbox 绘制代替）。
func TestTaskCheckBoxNotInInlineSpans(t *testing.T) {
	r := qaRenderer(t)
	r.src = []byte("- [ ] 待办事项\n- [x] 已完成事项\n")
	g := goldmark.New(goldmark.WithExtensions(extension.TaskList))
	doc := g.Parser().Parse(text.NewReader(r.src))
	list := doc.FirstChild().(*ast.List)
	var joined strings.Builder
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		for p := item.FirstChild(); p != nil; p = p.NextSibling() {
			for _, s := range r.collectSpans(p) {
				joined.WriteString(s.text)
			}
		}
	}
	got := joined.String()
	if strings.Contains(got, "[ ]") || strings.Contains(got, "[x]") {
		t.Fatalf("行内文本残留任务标记：%q", got)
	}
	if !strings.Contains(got, "待办事项") || !strings.Contains(got, "已完成事项") {
		t.Fatalf("任务项文字丢失：%q", got)
	}
}
