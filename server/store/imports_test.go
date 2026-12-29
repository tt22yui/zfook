package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestImportNotes(t *testing.T) {
	st := newTestStore(t)
	defer func() { _ = st.Close() }()

	created := time.Date(2024, 5, 1, 10, 0, 0, 0, time.Local)
	updated := time.Date(2024, 5, 2, 11, 0, 0, 0, time.Local)
	notes, errs := st.ImportNotes([]ImportNote{
		{Dir: "root/inbox", Title: "甲", Content: "正文甲 #标签", Tags: []string{"导入"}, Created: created, Updated: updated},
		{Dir: "root/inbox/sub", Title: "乙", Content: "正文乙"},
		{Dir: "root/notes", Title: "空的", Content: "   "}, // 空正文
		{Dir: "root/inbox", Title: "丙", Content: "正文丙\n\n# 标题"},
	})
	if len(notes) != 4 || len(errs) != 4 {
		t.Fatalf("len = %d/%d, want 4/4", len(notes), len(errs))
	}
	// 只有空正文那篇失败，其它三篇照常写入
	if !errors.Is(errs[2], ErrEmptyNote) {
		t.Fatalf("errs[2] = %v, want ErrEmptyNote", errs[2])
	}
	for _, i := range []int{0, 1, 3} {
		if errs[i] != nil || notes[i] == nil || notes[i].ID == "" {
			t.Fatalf("item %d failed: note=%v err=%v", i, notes[i], errs[i])
		}
	}

	// 时间保留（front matter + 磁盘 mtime 一起对齐）
	n0, err := st.ReadNote(notes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !n0.Created.Equal(created) || !n0.Updated.Equal(updated) {
		t.Fatalf("times = %v/%v, want %v/%v", n0.Created, n0.Updated, created, updated)
	}
	if len(n0.Tags) != 2 { // 手动标签「导入」+ 正文里的 #标签
		t.Fatalf("tags = %v", n0.Tags)
	}
	if info, err := os.Stat(st.notePath(notes[0].ID)); err != nil || !info.ModTime().Equal(updated) {
		t.Fatalf("mtime = %v (err=%v), want %v", info.ModTime(), err, updated)
	}

	// 子目录自动建好，笔记进到对应目录
	n1, err := st.ReadNote(notes[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if n1.Dir != "root/inbox/sub" {
		t.Fatalf("dir = %q, want inbox/sub", n1.Dir)
	}

	// 同一目录的多篇按入参顺序插到最前面（第一批在最上面）
	folder := st.mf.Folders["root/inbox"]
	if len(folder.Notes) < 2 || folder.Notes[0] != notes[0].ID || folder.Notes[1] != notes[3].ID {
		t.Fatalf("root/inbox notes = %v, want [%s %s ...]", folder.Notes, notes[0].ID, notes[3].ID)
	}
	// 索引同步更新：能按正文搜到
	hits, err := st.Search("正文乙", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || hits[0].ID != notes[1].ID {
		t.Fatalf("search = %+v", hits)
	}
	// 空正文那篇不该留下任何文件
	if _, err := os.Stat(filepath.Join(st.Root, NotesDirName)); err != nil {
		t.Fatal(err)
	}
	all, _ := os.ReadDir(filepath.Join(st.Root, NotesDirName))
	if len(all) != 3 {
		t.Fatalf("note files = %d, want 3", len(all))
	}

	// manifest 只落一次文件内容但记录完整：重启后目录归属不丢
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(st.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st2.Close() }()
	if got := len(st2.AllNoteMeta()); got != 3 {
		t.Fatalf("notes after reopen = %d, want 3", got)
	}
}

func TestReorderFolderNotes(t *testing.T) {
	st := newTestStore(t)
	defer func() { _ = st.Close() }()

	// 目录里原有一篇旧笔记
	oldNotes, errs := st.ImportNotes([]ImportNote{{Dir: "root/inbox", Title: "旧", Content: "旧正文"}})
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	// 两批导入：第二批每批都会插到顶部，模拟跨批后顺序颠倒
	b1, errs := st.ImportNotes([]ImportNote{
		{Dir: "root/inbox", Title: "甲", Content: "甲正文"},
		{Dir: "root/inbox", Title: "乙", Content: "乙正文"},
	})
	if errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	b2, errs := st.ImportNotes([]ImportNote{{Dir: "root/inbox", Title: "丙", Content: "丙正文"}})
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	// 收口前是倒的：丙 在最上面
	before := st.mf.Folders["root/inbox"].Notes
	if len(before) != 4 || before[0] != b2[0].ID {
		t.Fatalf("before reorder = %v", before)
	}

	// 按导入顺序排到最前，旧笔记保持在其后；无效 / 重复 id 忽略
	err := st.ReorderFolderNotes(map[string][]string{
		"root/inbox": {b1[0].ID, "不存在", b1[1].ID, b1[0].ID, b2[0].ID},
		"root/ghost": {oldNotes[0].ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := st.mf.Folders["root/inbox"].Notes
	want := []string{b1[0].ID, b1[1].ID, b2[0].ID, oldNotes[0].ID}
	if !sameStrings(got, want) {
		t.Fatalf("after reorder = %v, want %v", got, want)
	}
	// 再跑一次相同顺序不应产生变化（幂等）
	if err := st.ReorderFolderNotes(map[string][]string{"root/inbox": want}); err != nil {
		t.Fatal(err)
	}
	if !sameStrings(st.mf.Folders["root/inbox"].Notes, want) {
		t.Fatalf("not idempotent: %v", st.mf.Folders["root/inbox"].Notes)
	}
	// 顺序落盘：重新打开后仍一致
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(st.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st2.Close() }()
	if !sameStrings(st2.mf.Folders["root/inbox"].Notes, want) {
		t.Fatalf("order after reopen = %v, want %v", st2.mf.Folders["root/inbox"].Notes, want)
	}
}
