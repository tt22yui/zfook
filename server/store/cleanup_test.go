package store

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var png1x1 = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0}

func TestUploadUsesSnowflakeName(t *testing.T) {
	s := newTestStore(t)
	url, err := s.SaveUpload("screenshot.png", png1x1)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Base(url)
	id := strings.TrimSuffix(base, ".png")
	if !isSnowID(id) {
		t.Fatalf("附件名应为雪花 base36 ID，实际 %q", base)
	}
	if !regexp.MustCompile(`^[0-9a-z]{4,16}\.png$`).MatchString(base) {
		t.Fatalf("附件名格式不对: %q", base)
	}
	url2, err := s.SaveUpload("another.png", png1x1)
	if err != nil {
		t.Fatal(err)
	}
	if url == url2 {
		t.Fatalf("连续上传不应重名: %q", url)
	}
}

func TestCleanupUnreferencedAttachments(t *testing.T) {
	s := newTestStore(t)

	// 旧文件：上传后把 mtime 拨到过去，避免受保护期影响
	age := func(url string) string {
		rel := strings.TrimPrefix(url, "/attachments/")
		p := filepath.Join(s.AttachmentsRoot(), filepath.FromSlash(rel))
		old := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		return p
	}

	refURL, err := s.SaveUpload("ref.png", png1x1)
	if err != nil {
		t.Fatal(err)
	}
	refPath := age(refURL)
	orphanURL, err := s.SaveUpload("orphan.png", png1x1)
	if err != nil {
		t.Fatal(err)
	}
	orphanPath := age(orphanURL)
	freshURL, err := s.SaveUpload("fresh.png", png1x1)
	if err != nil {
		t.Fatal(err)
	}
	// freshURL 不拨时间：仍在保护期内，不应被删

	n, err := s.CreateNote("root", "引用图片 ![]("+refURL+")\n", nil, "有图")
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.CleanupUnreferencedAttachments()
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 1 {
		t.Fatalf("应只清理 1 张未引用图片，实际 removed=%d skipped=%d", res.Removed, res.Skipped)
	}
	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Fatalf("未引用图片应被删除: %v", err)
	}
	if _, err := os.Stat(refPath); err != nil {
		t.Fatalf("被笔记引用的图片不能删: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.AttachmentsRoot(), filepath.FromSlash(strings.TrimPrefix(freshURL, "/attachments/")))); err != nil {
		t.Fatalf("保护期内的新图不能删: %v", err)
	}

	// 笔记进回收站后仍然引用图片（可恢复），不能删
	if _, err := s.DeleteNote(n.ID); err != nil {
		t.Fatal(err)
	}
	res, err = s.CleanupUnreferencedAttachments()
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 0 {
		t.Fatalf("回收站里的笔记仍引用图片，不应清理，removed=%d", res.Removed)
	}
	if _, err := os.Stat(refPath); err != nil {
		t.Fatalf("回收站引用图片被误删: %v", err)
	}

	// 彻底删除回收站笔记后，引用消失，图片才能清理
	if err := s.DestroyTrash(n.ID); err != nil {
		t.Fatal(err)
	}
	age(freshURL)
	res, err = s.CleanupUnreferencedAttachments()
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 2 {
		t.Fatalf("彻底删除后应清理 2 张图片，实际 %d", res.Removed)
	}
	if _, err := os.Stat(refPath); !os.IsNotExist(err) {
		t.Fatalf("引用失效后的图片应被删除: %v", err)
	}
}

func TestCollectAttachmentRefs(t *testing.T) {
	refs := map[string]bool{}
	text := "![a](/attachments/2026/12/abc123.png) 和 ![](/attachments/2026/12/def-xyz.webp?x=1#f)\n" +
		"还有重复 /attachments/2026/12/abc123.png 以及 ![b](/attachments/2026/12/%E5%9B%BE.png)"
	collectAttachmentRefs(text, refs)
	for _, want := range []string{"2026/12/abc123.png", "2026/12/def-xyz.webp", "2026/12/图.png"} {
		if !refs[want] {
			t.Fatalf("缺少引用 %q，实际 %v", want, refs)
		}
	}
	if refs["2026/12/abc123.png?x=1"] {
		t.Fatalf("不应把查询串算进路径: %v", refs)
	}
}
