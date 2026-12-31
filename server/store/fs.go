package store

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// janitorInterval 是后台回收站清理的间隔（测试里会临时调小）。
var janitorInterval = 6 * time.Hour

var (
	ErrInvalidID  = errors.New("invalid note id")
	ErrInvalidDir = errors.New("invalid directory")
	// ErrRootProtected 顶层容器 root 受保护：不可重命名、移动或删除。
	ErrRootProtected = errors.New("root directory is protected")
	ErrNotFound      = errors.New("not found")
	ErrEmptyNote     = errors.New("empty note")
	ErrConflict      = errors.New("already exists")
	// ErrDirNotEmpty 删除目录要求目录完全为空（没有笔记也没有子目录）。
	ErrDirNotEmpty = errors.New("directory not empty")
)

// Store 是数据目录的唯一读写入口。所有磁盘操作都经过它。
// 笔记正文扁平落在 /data/notes/<雪花ID>.md；目录树、目录顺序、笔记顺序与回收站归属
// 记在 /data/dirs.json（由 s.mf 持有并加锁访问）。
type Store struct {
	Root string
	idx  *Index
	mu   sync.RWMutex
	mf   *manifest
	sf   snowGenerator

	// janitorOnce / janitorStop / janitorDone 管后台回收站清理（保活 30 天自动清理，不必等重启）。
	janitorOnce sync.Once
	janitorStop chan struct{}
	// janitorDone 在清理 goroutine 真正退出时关闭，stopJanitor 等它，避免
	// purgeOnce 落在 Close() 之后（索引已关闭还在写库）。
	janitorDone chan struct{}
}

// Open 准备数据目录（notes / attachments / .trash），必要时迁移旧结构，
// 加载并自愈 dirs.json，清理过期回收站，最后建立索引。
func Open(root string) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	root = abs
	for _, d := range []string{NotesDirName, AttachmentsDirName, TrashDirName} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return nil, err
		}
	}
	s := &Store{Root: root}
	_, statErr := os.Stat(filepath.Join(root, DirsFileName))
	hasManifest := statErr == nil
	if !hasManifest && needsMigration(root) {
		s.mf = newManifest()
		if err := s.migrateLegacy(); err != nil {
			return nil, err
		}
		s.reconcileLocked()
		if err := s.saveManifestLocked(); err != nil {
			return nil, err
		}
	} else {
		mf, missingOrCorrupt, err := s.loadManifest()
		if err != nil {
			return nil, err
		}
		s.mf = mf
		migrated := false
		// 旧 schema（无 root/ 前缀）迁移必须排在 reconcile **之前**：
		// 否则收紧后的 validFolderPath 会把未前缀的旧键当非法目录直接删掉，老数据目录树会消失。
		if s.mf.needsRootMigration() {
			if err := s.migrateRootSchema(); err != nil {
				return nil, err
			}
			migrated = true
		}
		changed := s.reconcileLocked()
		if changed || migrated || missingOrCorrupt {
			if err := s.saveManifestLocked(); err != nil {
				return nil, err
			}
		}
	}
	if s.purgeExpiredLocked() {
		if err := s.saveManifestLocked(); err != nil {
			return nil, err
		}
	}
	idx, err := OpenIndex(filepath.Join(root, IndexFileName))
	if err != nil {
		return nil, err
	}
	s.idx = idx
	if err := s.syncIndexLocked(); err != nil {
		idx.Close()
		return nil, err
	}
	s.startJanitor()
	return s, nil
}

// Close 停掉后台清理并关闭索引。
func (s *Store) Close() error {
	s.stopJanitor()
	if s.idx != nil {
		return s.idx.Close()
	}
	return nil
}

/* ---------------- 回收站后台清理 ---------------- */

// startJanitor 起一个低频定时器定期清理过期回收站（TrashKeepDays 天到期）。
// 只在启动时跑一次的话，长期不重启的实例（NAS / docker restart: unless-stopped）
// 会一直不清理，与「30 天后自动清理」的承诺不符。
func (s *Store) startJanitor() {
	s.janitorOnce.Do(func() {
		every := janitorInterval
		if every <= 0 {
			every = 6 * time.Hour
		}
		stop := make(chan struct{})
		done := make(chan struct{})
		s.janitorStop = stop
		s.janitorDone = done
		// 未引用附件清理单独一个 24h 定时器（与 6h 回收站清理互不影响）
		cleanEvery := attachmentCleanupInterval
		if cleanEvery <= 0 {
			cleanEvery = 24 * time.Hour
		}
		go func() {
			defer close(done)
			t := time.NewTicker(every)
			defer t.Stop()
			ct := time.NewTicker(cleanEvery)
			defer ct.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					s.purgeOnce()
				case <-ct.C:
					if res, err := s.CleanupUnreferencedAttachments(); err != nil {
						log.Printf("zfook: 清理未引用图片失败: %v", err)
					} else if res.Removed > 0 {
						log.Printf("zfook: 已清理 %d 张未引用图片，释放 %d 字节", res.Removed, res.Freed)
					}
				}
			}
		}()
	})
}

// stopJanitor 停掉后台清理，并等清理 goroutine 真正退出（可重复调用）。。
func (s *Store) stopJanitor() {
	if s.janitorStop == nil {
		return
	}
	close(s.janitorStop)
	s.janitorStop = nil
	if done := s.janitorDone; done != nil {
		<-done
		s.janitorDone = nil
	}
}

// purgeOnce 跑一次回收站清理：与正常读写同一把写锁，manifest 有变化才回写。
func (s *Store) purgeOnce() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.purgeExpiredLocked() {
		if err := s.saveManifestLocked(); err != nil {
			log.Printf("zfook: 保存 dirs.json 失败（回收站清理）: %v", err)
		}
	}
}

/* ---------------- id / path helpers ---------------- */

// CleanID 校验并归一化笔记 id（雪花 base36，允许带 .md 后缀）。
func CleanID(id string) (string, error) {
	id = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(id, "\\", "/")))
	id = strings.TrimSuffix(id, ".md")
	if !isSnowID(id) {
		return "", ErrInvalidID
	}
	return id, nil
}

// CleanDir 校验并归一化目录路径（严格入口）。
// 合法 ⇔ 结果为 "root" 或 "root/..."，且每段非空、非 "." / ".."、非隐藏（不以 "." 开头）。
// 首尾空白与首尾斜杠会被裁掉（"root/a/" → "root/a"）；其余一律 ErrInvalidDir。
func CleanDir(dir string) (string, error) {
	clean, err := cleanLegacyPath(dir)
	if err != nil {
		return "", err
	}
	if clean != RootDir && !strings.HasPrefix(clean, RootDir+"/") {
		return "", ErrInvalidDir
	}
	return clean, nil
}

// NormDir 是「空即根」入口：""（或纯空白）→ root，其它交给 CleanDir 严格校验。
func NormDir(dir string) (string, error) {
	if strings.TrimSpace(strings.ReplaceAll(dir, "\\", "/")) == "" {
		return RootDir, nil
	}
	return CleanDir(dir)
}

// FallbackDir 是「非法回退 root」的兜底入口：空或非法路径一律返回 root。
// 只用于导入 targetDir、folderFor 这类"陈旧客户端传了什么都不能失败"的场景。
func FallbackDir(dir string) string {
	clean, err := NormDir(dir)
	if err != nil {
		return RootDir
	}
	return clean
}

// IsRootDir 判断是否为顶层容器 root（受保护，不可重命名 / 移动 / 删除）。
func IsRootDir(d string) bool { return d == RootDir }

// notePath 返回扁平笔记文件的绝对路径（id 需已通过 CleanID）。
func (s *Store) notePath(id string) string {
	return filepath.Join(s.Root, NotesDirName, id+".md")
}

// trashPath 返回回收站里笔记文件的绝对路径（id 需已通过 CleanID）。
func (s *Store) trashPath(id string) string {
	return filepath.Join(s.Root, TrashDirName, id+".md")
}

func dirOf(id string) string {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		return id[:i]
	}
	return ""
}

func baseOf(id string) string {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		return id[i+1:]
	}
	return id
}

/* ---------------- atomic file IO ---------------- */

// writeAtomic 写同目录 .tmp → fsync → rename，避免断电留下半截文件。
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// WriteFileAtomic 原子写一个普通文件（同目录临时文件 → fsync → rename）。
// 导出给导入任务写 job.json 之类的非笔记文件复用同一套原子写逻辑。
func WriteFileAtomic(path string, data []byte) error {
	return writeAtomic(path, data)
}

// writeAtomicFast 与 writeAtomic 同样走「临时文件 → rename」的原子替换，但跳过 fsync。
// 批量把笔记移入回收站时原文件仍在磁盘上，失败可整体回滚，不需要逐个刷盘；
// 把 N 次 fsync 减少为 0 次（后续 manifest 保存仍会 fsync），大目录删除不再卡住请求。
func writeAtomicFast(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// removeWithRetry 删除文件，失败时短暂重试（Windows 上杀毒 / 索引服务偶发占用文件，
// 表现为「删到一半突然报错」）。文件本就不存在视为成功。
func removeWithRetry(path string) error {
	var last error
	for i := 0; i < 4; i++ {
		err := os.Remove(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		last = err
		time.Sleep(time.Duration(15*(i+1)) * time.Millisecond)
	}
	return last
}

// fileModTime 取文件真实的修改时间（拿不到时退回 fallback）。
// 索引对账（syncIndexLocked）是拿索引里记的 mtime 和磁盘文件的 ModTime 比，
// 所以这里必须用磁盘上的时间，不能用写入前内存里的 time.Now()——否则每次启动都会
// 判定「mtime 变了」而全量重建索引。
func fileModTime(path string, fallback time.Time) time.Time {
	if info, err := os.Stat(path); err == nil {
		return info.ModTime()
	}
	return fallback
}

/* ---------------- random / filename ---------------- */

func randomBase36(n int) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// 极端情况下退化为时间戳，不阻塞写入
		return fmt.Sprintf("%x", time.Now().UnixNano())[:n]
	}
	for i := range buf {
		buf[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(buf)
}

/* ---------------- parse / render ---------------- */

func parseFile(id string, raw []byte, modTime time.Time) *Note {
	fm, body := splitFrontMatter(string(raw))
	created := fm.Created
	if created.IsZero() {
		created = modTime
	}
	updated := fm.Updated
	if updated.IsZero() {
		updated = modTime
	}
	return &Note{
		ID:        id,
		Title:     fm.Title,
		Content:   body,
		Tags:      ExtractTags(body, fm.Tags),
		Created:   created,
		Updated:   updated,
		DeletedAt: fm.DeletedAt,
	}
}

func renderNote(n *Note) []byte {
	fm := frontMatter{
		Tags:      n.Tags,
		Title:     n.Title,
		Created:   n.Created,
		Updated:   n.Updated,
		DeletedAt: n.DeletedAt,
	}
	// 读时会把正文 #tag 与 front matter 取并集去重，这里全部写回
	return []byte(fm.serialize(n.Content))
}

/* ---------------- notes ---------------- */

// readNoteUnlocked 读取单篇笔记并带上 manifest 里的目录。调用方需持有 s.mu（读锁或写锁）。
func (s *Store) readNoteUnlocked(clean string) (*Note, error) {
	p := s.notePath(clean)
	info, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	n := parseFile(clean, raw, info.ModTime())
	// 旧笔记 front matter 没有 title：读取时按正文首行回退，保持与列表 / 导出标题一致
	n.Title = EffectiveTitle(n.Title, n.Content)
	if s.mf != nil {
		n.Dir = s.mf.folderFor(clean)
	}
	return n, nil
}

// ReadNote 读取单篇笔记（正文不含 front matter）。
func (s *Store) ReadNote(id string) (*Note, error) {
	clean, err := CleanID(id)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readNoteUnlocked(clean)
}

// CreateNote 在指定目录下新建一篇落盘笔记（雪花 ID 文件名，落到目录顶部）。空内容拒绝落盘。
// dir 为空 / 目标目录不存在时落到根级（root），**不**自动建目录（陈旧前端不会把已删目录复活）。
// title 可选：给了非空标题就用它，为空 / 未给时按正文首行前 30 字符回填。
func (s *Store) CreateNote(dir, content string, tags []string, titleOpt ...string) (*Note, error) {
	dirC, err := NormDir(dir)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(content) == "" {
		return nil, ErrEmptyNote
	}
	title := ""
	if len(titleOpt) > 0 {
		title = cleanTitle(titleOpt[0])
	}
	if title == "" {
		title = DeriveTitle(content)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// 目标目录不存在（例如陈旧前端仍在用已被删掉的目录）：落到根级，不自动建目录
	if _, ok := s.mf.Folders[dirC]; !ok {
		dirC = RootDir
	}
	if _, err := s.ensureFolderEntryLocked(dirC); err != nil {
		return nil, err
	}
	id, err := s.allocIDLocked()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	n := &Note{
		ID:      id,
		Dir:     dirC,
		Title:   title,
		Content: strings.ReplaceAll(content, "\r\n", "\n"),
		Tags:    ExtractTags(content, tags),
		Created: now,
		Updated: now,
	}
	if err := writeAtomic(s.notePath(id), renderNote(n)); err != nil {
		return nil, err
	}
	fe := s.mf.Folders[dirC]
	fe.Notes = append([]string{id}, fe.Notes...)
	if err := s.saveManifestLocked(); err != nil {
		return nil, err
	}
	if err := s.indexNote(n, fileModTime(s.notePath(id), now)); err != nil {
		return nil, err
	}
	return n, nil
}

// allocIDLocked 生成一个未占用的雪花 ID（同时避开 notes 与 .trash 里的文件）。
func (s *Store) allocIDLocked() (string, error) {
	for i := 0; i < 16; i++ {
		id := s.sf.next()
		if _, err := os.Stat(s.notePath(id)); err == nil {
			continue
		}
		if _, err := os.Stat(s.trashPath(id)); err == nil {
			continue
		}
		return id, nil
	}
	return "", errors.New("failed to allocate note id")
}

// dropRemovedInlineTags 去掉那些「旧正文里有 #标签、新正文里已删掉」的标签，
// 让删掉正文里的 #tag 时标签跟着消失；旧正文里本来就没有的（手动）标签原样保留。
func dropRemovedInlineTags(tags []string, oldContent, newContent string) []string {
	still := map[string]bool{}
	for _, t := range InlineTags(newContent) {
		still[t] = true
	}
	removed := map[string]bool{}
	for _, t := range InlineTags(oldContent) {
		if !still[t] {
			removed[t] = true
		}
	}
	if len(removed) == 0 {
		return tags
	}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if !removed[t] {
			out = append(out, t)
		}
	}
	return out
}

// UpdateNote 覆盖保存正文与标签；updated 刷新，created 与目录归属保留。
// title 为 nil 或清理后为空时按新正文首行前 30 字符回填；给了标题就保留标题不动。
func (s *Store) UpdateNote(id, content string, tags []string, title *string) (*Note, error) {
	clean, err := CleanID(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.notePath(clean)
	info, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	old := parseFile(clean, raw, info.ModTime())
	now := time.Now()
	if tags == nil {
		tags = old.Tags
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	// 旧正文里由 #标签 自动提取、新正文里已删掉的标签同步移除；
	// 手动添加（没在正文里出现过）的标签不受影响。
	tags = dropRemovedInlineTags(tags, old.Content, content)
	titleVal := ""
	if title != nil {
		titleVal = cleanTitle(*title)
	}
	if titleVal == "" {
		titleVal = DeriveTitle(content)
	}
	n := &Note{
		ID:      clean,
		Dir:     s.mf.folderFor(clean),
		Title:   titleVal,
		Content: content,
		Tags:    ExtractTags(content, tags),
		Created: old.Created,
		Updated: now,
	}
	if err := writeAtomic(p, renderNote(n)); err != nil {
		return nil, err
	}
	if err := s.indexNote(n, fileModTime(p, now)); err != nil {
		return nil, err
	}
	return n, nil
}

/* ---------------- trash ---------------- */

// DeleteNote 把笔记移进 .trash/<id>.md 并在 front matter 记 deleted，同时记下原目录与原位置。
func (s *Store) DeleteNote(id string) (*Note, error) {
	clean, err := CleanID(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.notePath(clean)
	info, err := os.Stat(src)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return nil, err
	}
	n := parseFile(clean, raw, info.ModTime())
	n.Dir = s.mf.folderFor(clean)
	now := time.Now()
	n.DeletedAt = &now
	if err := writeAtomic(s.trashPath(clean), renderNote(n)); err != nil {
		return nil, err
	}
	if err := os.Remove(src); err != nil {
		return nil, err
	}
	index := 0
	if oe := s.mf.Folders[n.Dir]; oe != nil {
		for i, x := range oe.Notes {
			if x == clean {
				index = i
				break
			}
		}
		oe.Notes, _ = removeStr(oe.Notes, clean)
	}
	if s.mf.Trash == nil {
		s.mf.Trash = map[string]*trashEntry{}
	}
	s.mf.Trash[clean] = &trashEntry{Folder: n.Dir, Index: index}
	if err := s.saveManifestLocked(); err != nil {
		return nil, err
	}
	s.idx.remove(clean)
	return n, nil
}

// RestoreTrash 从回收站恢复到原目录原位置（目录已不存在或记录失效则回到 root 顶部）。
func (s *Store) RestoreTrash(id string) (*Note, error) {
	clean, err := CleanID(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.trashPath(clean)
	info, err := os.Stat(src)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	dst := s.notePath(clean)
	if _, err := os.Stat(dst); err == nil {
		return nil, ErrConflict
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return nil, err
	}
	n := parseFile(clean, raw, info.ModTime())
	n.Title = EffectiveTitle(n.Title, n.Content)
	n.DeletedAt = nil
	n.Updated = time.Now()
	if err := writeAtomic(dst, renderNote(n)); err != nil {
		return nil, err
	}
	_ = os.Remove(src)
	te := s.mf.Trash[clean]
	delete(s.mf.Trash, clean)
	dirC, index := RootDir, 0
	if te != nil {
		if validFolderPath(te.Folder) {
			dirC = te.Folder
		}
		index = te.Index
	}
	if _, ok := s.mf.Folders[dirC]; !ok {
		dirC, index = RootDir, 0
	}
	if _, err := s.ensureFolderEntryLocked(dirC); err != nil {
		return nil, err
	}
	fe := s.mf.Folders[dirC]
	fe.Notes = insertStr(fe.Notes, clampIndex(index, len(fe.Notes)), clean)
	if err := s.saveManifestLocked(); err != nil {
		return nil, err
	}
	n.Dir = dirC
	if info2, err := os.Stat(dst); err == nil {
		_ = s.indexNote(n, info2.ModTime())
	}
	return n, nil
}

// DestroyTrash 彻底删除回收站里的一篇（唯一真正删除笔记文件的地方）。
func (s *Store) DestroyTrash(id string) error {
	clean, err := CleanID(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.trashPath(clean)
	if _, err := os.Stat(p); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	if err := os.Remove(p); err != nil {
		return err
	}
	if _, ok := s.mf.Trash[clean]; ok {
		delete(s.mf.Trash, clean)
		if err := s.saveManifestLocked(); err != nil {
			return err
		}
	}
	return nil
}

// ListTrash 列出回收站里的笔记（按删除时间倒序）。
func (s *Store) ListTrash() ([]NoteMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries, err := os.ReadDir(filepath.Join(s.Root, TrashDirName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []NoteMeta{}, nil
		}
		return nil, err
	}
	out := make([]NoteMeta, 0)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".md")
		if !isSnowID(id) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(s.trashPath(id))
		if err != nil {
			continue
		}
		n := parseFile(id, raw, info.ModTime())
		n.Dir = RootDir
		if te := s.mf.Trash[id]; te != nil && validFolderPath(te.Folder) {
			n.Dir = te.Folder
		}
		out = append(out, n.Meta())
	}
	sort.Slice(out, func(i, j int) bool {
		var ti, tj time.Time
		if out[i].DeletedAt != nil {
			ti = *out[i].DeletedAt
		}
		if out[j].DeletedAt != nil {
			tj = *out[j].DeletedAt
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// purgeExpiredLocked 清理回收站里删除超过 TrashKeepDays 天的笔记，返回是否有改动。
func (s *Store) purgeExpiredLocked() bool {
	entries, err := os.ReadDir(filepath.Join(s.Root, TrashDirName))
	if err != nil {
		return false
	}
	now := time.Now()
	changed := false
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".md")
		if !isSnowID(id) {
			continue
		}
		p := s.trashPath(id)
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		fm, _ := splitFrontMatter(string(raw))
		if fm.DeletedAt != nil && now.Sub(*fm.DeletedAt) >= TrashKeepDays*24*time.Hour {
			if os.Remove(p) == nil {
				if _, ok := s.mf.Trash[id]; ok {
					delete(s.mf.Trash, id)
				}
				changed = true
			}
		}
	}
	return changed
}

// DaysLeft 返回距彻底清理还剩几天。
func DaysLeft(deletedAt *time.Time) int {
	if deletedAt == nil {
		return 0
	}
	used := int(time.Since(*deletedAt).Hours() / 24)
	left := TrashKeepDays - used
	if left < 0 {
		return 0
	}
	return left
}

/* ---------------- walk ---------------- */

// AllDirs 按 manifest 的先序（从 root 开始，第 0 个就是 root）返回全部目录路径；同一层按自定义顺序。
func (s *Store) AllDirs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0)
	visited := map[string]bool{}
	var walk func(f string)
	walk = func(f string) {
		if visited[f] {
			return
		}
		visited[f] = true
		e, ok := s.mf.Folders[f]
		if !ok {
			return
		}
		out = append(out, f)
		for _, c := range e.Dirs {
			if dirOf(c) == f {
				walk(c)
			}
		}
	}
	walk(RootDir)
	// 保险：理论上所有目录都在 root 之下可达，不可达的也按名字列出
	rest := make([]string, 0)
	for f := range s.mf.Folders {
		if !visited[f] {
			rest = append(rest, f)
		}
	}
	sort.Strings(rest)
	for _, f := range rest {
		walk(f)
	}
	return out
}
