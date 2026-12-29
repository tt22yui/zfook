package store

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 本文件负责 v1 → v2 的目录模型迁移（引入隐藏根目录 root）。
// 它与 migrate.go 的「旧磁盘布局迁移」（inbox/notes 真实目录 → 扁平雪花 ID）并列、互不干扰：
// 两者的触发条件不同（有没有 dirs.json），产物却必须是同一种结构（路径一律 root/...）。

// RootSchemaBackupName 是迁移前目录清单的备份文件名（与 dirs.json 同目录）。
const RootSchemaBackupName = DirsFileName + ".pre-root.bak"

// cleanLegacyPath 是旧（无 root 前缀）时代的目录路径归一：裁掉首尾空白与斜杠、拒绝空段 / . / .. / 隐藏段。
// 它只被 CleanDir（再加 root 前缀校验）与迁移代码使用。
func cleanLegacyPath(dir string) (string, error) {
	dir = strings.TrimSpace(strings.ReplaceAll(dir, "\\", "/"))
	dir = strings.Trim(dir, "/")
	if dir == "" || dir == "." {
		return "", ErrInvalidDir
	}
	parts := strings.Split(dir, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.HasPrefix(p, ".") {
			return "", ErrInvalidDir
		}
	}
	return strings.Join(parts, "/"), nil
}

// isLegacyTopDir 判断是否是旧 schema 的顶层目录键（无 "/"，即 v1 的 Roots 成员）。
func isLegacyTopDir(d string) bool { return d != "" && !strings.Contains(d, "/") }

// needsRootMigration 判断 manifest 是否还是 v1（无 root 前缀）结构。
// 双保险：版本号负责正常路径，键前缀校验负责"手工改过文件 / 半迁移"的兜底。
// 幂等：迁移完成后两个条件都不再成立。
func (m *manifest) needsRootMigration() bool {
	if m.Version < manifestVersion {
		return true
	}
	for k := range m.Folders {
		if k != RootDir && !strings.HasPrefix(k, RootDir+"/") {
			return true
		}
	}
	for _, t := range m.Trash {
		if t != nil && t.Folder != "" && t.Folder != RootDir && !strings.HasPrefix(t.Folder, RootDir+"/") {
			return true
		}
	}
	return false
}

// migrateRootSchema 把 v1 目录清单迁移成 v2：所有旧键加 root/ 前缀（零特例，旧顶层叫 root 的
// 就变成普通子目录 root/root），Dirs 同步前缀，旧 Roots 保序作为 Folders["root"].Dirs 再补其余旧顶层，
// 回收站 Folder 一起前缀化（空 → root）。调用方需已持有 manifest（Open 单线程阶段）并随后 reconcile + 保存。
func (s *Store) migrateRootSchema() error {
	if s.mf == nil || !s.mf.needsRootMigration() {
		return nil
	}
	backupOnce(filepath.Join(s.Root, DirsFileName), filepath.Join(s.Root, RootSchemaBackupName))

	old := s.mf
	nf := make(map[string]*folderEntry, len(old.Folders)+1)
	for k, e := range old.Folders {
		if e == nil {
			continue
		}
		cleanOld, err := cleanLegacyPath(k)
		if err != nil {
			// 键本身不合法（脏数据）：丢弃，由 reconcile 之后按磁盘笔记补回 root
			continue
		}
		nk := RootDir + "/" + cleanOld
		nf[nk] = &folderEntry{
			Dirs:  prefixDirList(e.Dirs),
			Notes: append([]string{}, e.Notes...),
			Color: e.Color,
		}
	}

	// 顶层顺序：旧 Roots 保序（存在才留），其余旧顶层键按名字追加
	rootEntry := &folderEntry{Dirs: []string{}, Notes: []string{}}
	seen := make(map[string]bool, len(old.Folders))
	for _, r := range old.Roots {
		clean, err := cleanLegacyPath(r)
		if err != nil || seen[clean] {
			continue
		}
		nk := RootDir + "/" + clean
		if _, ok := nf[nk]; !ok {
			continue
		}
		seen[clean] = true
		rootEntry.Dirs = append(rootEntry.Dirs, nk)
	}
	rest := make([]string, 0, len(old.Folders))
	for k := range old.Folders {
		clean, err := cleanLegacyPath(k)
		if err != nil || !isLegacyTopDir(clean) || seen[clean] {
			continue
		}
		rest = append(rest, clean)
	}
	sort.Strings(rest)
	for _, k := range rest {
		nk := RootDir + "/" + k
		if _, ok := nf[nk]; !ok {
			continue
		}
		seen[k] = true
		rootEntry.Dirs = append(rootEntry.Dirs, nk)
	}
	nf[RootDir] = rootEntry

	// 回收站：Folder 前缀化（空 → root，已是 root 形态的保持不变）
	if old.Trash != nil {
		for _, t := range old.Trash {
			if t == nil {
				continue
			}
			clean, err := cleanLegacyPath(t.Folder)
			if err != nil {
				t.Folder = RootDir
				continue
			}
			if clean == RootDir || strings.HasPrefix(clean, RootDir+"/") {
				t.Folder = clean
				continue
			}
			t.Folder = RootDir + "/" + clean
		}
	}

	s.mf.Folders = nf
	s.mf.Roots = nil
	s.mf.Version = manifestVersion
	log.Printf("zfook: 目录模型迁移完成（旧顶层 %d 个 → root/...，备份 %s）", len(rootEntry.Dirs), RootSchemaBackupName)
	return nil
}

// prefixDirList 给旧 Dirs 列表里的每个路径加上 root/ 前缀（顺序不变）。
func prefixDirList(list []string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		clean, err := cleanLegacyPath(v)
		if err != nil {
			continue
		}
		out = append(out, RootDir+"/"+clean)
	}
	return out
}

// backupOnce 只在 dst 不存在时把 src 原样复制过去（已存在不覆盖，保住用户留下的回滚点）。
// 失败只记日志不阻断启动：迁移本身是幂等的，最坏情况是没有回滚点。
func backupOnce(src, dst string) {
	if _, err := os.Stat(dst); err == nil {
		return
	} else if !errors.Is(err, fs.ErrNotExist) {
		log.Printf("zfook: 检查迁移备份 %s 失败: %v", dst, err)
		return
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		log.Printf("zfook: 读取 %s 失败，跳过迁移备份: %v", src, err)
		return
	}
	if err := writeAtomic(dst, raw); err != nil {
		log.Printf("zfook: 写入迁移备份 %s 失败: %v", dst, err)
	}
}
