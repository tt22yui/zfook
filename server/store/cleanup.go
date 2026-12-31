package store

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// attachmentCleanupInterval 未引用附件自动清理间隔（测试里会临时调小）。
var attachmentCleanupInterval = 24 * time.Hour

// attachmentGracePeriod 刚上传的图片即使暂时没被正文引用也不删：
// 用户可能上传后正文还没保存（防抖 / 未提交），此时磁盘上的笔记里还看不到引用。
// 只清理超过这个时间且没有被 notes/ 或 .trash/ 里任何笔记引用的附件。
var attachmentGracePeriod = 24 * time.Hour

// AttachmentCleanupResult 一次未引用附件清理的结果。
type AttachmentCleanupResult struct {
	// Removed 删除的附件数量
	Removed int `json:"removed"`
	// Freed 释放的字节数
	Freed int64 `json:"freed"`
	// Skipped 命中引用或仍在保护期内而跳过的附件数量
	Skipped int `json:"skipped"`
}

// CleanupUnreferencedAttachments 清理 attachments/ 下未被任何笔记（含回收站里可恢复的笔记）引用的图片。
// 只删除修改时间早于 attachmentGracePeriod 的文件，避免误删刚上传、正文尚未落盘的图片。
func (s *Store) CleanupUnreferencedAttachments() (AttachmentCleanupResult, error) {
	var res AttachmentCleanupResult
	refs := map[string]bool{}
	for _, dir := range []string{NotesDirName, TrashDirName} {
		root := filepath.Join(s.Root, dir)
		entries, err := os.ReadDir(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return res, err
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(root, e.Name()))
			if err != nil {
				continue
			}
			collectAttachmentRefs(string(raw), refs)
		}
	}

	attRoot := s.AttachmentsRoot()
	cutoff := time.Now().Add(-attachmentGracePeriod)
	err := filepath.WalkDir(attRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(attRoot, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if refs[rel] {
			res.Skipped++
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		// 保护期内（刚上传 / 正在编辑）不动
		if info.ModTime().After(cutoff) {
			res.Skipped++
			return nil
		}
		if rmErr := os.Remove(p); rmErr != nil {
			if !os.IsNotExist(rmErr) {
				return nil
			}
			return nil
		}
		res.Removed++
		res.Freed += info.Size()
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return res, err
	}
	return res, nil
}

// isAttachmentPathByte 判断字符是否能出现在附件相对路径里。
func isAttachmentPathByte(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		return true
	case b == '/' || b == '.' || b == '-' || b == '_' || b == '%' || b == '~':
		return true
	}
	return false
}

// collectAttachmentRefs 从笔记文本里提取所有 attachments/ 引用（去掉 /attachments/ 前缀与查询串）。
func collectAttachmentRefs(text string, out map[string]bool) {
	const prefix = "attachments/"
	for i := 0; ; {
		j := strings.Index(text[i:], prefix)
		if j < 0 {
			return
		}
		start := i + j + len(prefix)
		end := start
		for end < len(text) && isAttachmentPathByte(text[end]) {
			end++
		}
		raw := text[start:end]
		// 去掉末尾粘上的标点
		raw = strings.TrimRight(raw, ".")
		if raw != "" {
			if dec, err := pathUnescape(raw); err == nil && dec != "" {
				raw = dec
			}
			clean := strings.TrimPrefix(path.Clean("/"+raw), "/")
			if clean != "" && !strings.HasPrefix(clean, "..") {
				out[clean] = true
			}
		}
		i = end
		if i >= len(text) {
			return
		}
	}
}

// pathUnescape 解 %XX 转义（只处理常见 UTF-8 百分号编码，失败原样返回）。
func pathUnescape(s string) (string, error) {
	if !strings.Contains(s, "%") {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			hi, ok1 := hexVal(s[i+1])
			lo, ok2 := hexVal(s[i+2])
			if ok1 && ok2 {
				b.WriteByte(hi<<4 | lo)
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String(), nil
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
