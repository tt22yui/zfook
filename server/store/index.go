package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

// Index 是 SQLite FTS5 索引，只服务搜索与 mtime 比对；随时可删掉重建。
type Index struct {
	db *sql.DB
	mu sync.Mutex
	// ftsTable 记录实际建表用的 tokenizer：trigram 支持中文子串，失败时退回 unicode61。
	ftsTable string
}

// OpenIndex 打开 / 创建 .index.db。
func OpenIndex(path string) (*Index, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	idx := &Index{db: db, ftsTable: "notes_fts"}
	if err := idx.init(); err != nil {
		db.Close()
		return nil, err
	}
	return idx, nil
}

func (x *Index) init() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS note_cache (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL DEFAULT '',
			body TEXT NOT NULL DEFAULT '',
			tags TEXT NOT NULL DEFAULT '',
			updated TEXT NOT NULL DEFAULT '',
			mtime INTEGER NOT NULL DEFAULT 0
		)`,
	}
	for _, s := range stmts {
		if _, err := x.db.Exec(s); err != nil {
			return err
		}
	}
	create := func(tokenizer string) error {
		_, err := x.db.Exec(fmt.Sprintf(`CREATE VIRTUAL TABLE IF NOT EXISTS notes_fts USING fts5(
			id UNINDEXED, title, body, tags,
			tokenize = '%s'
		)`, tokenizer))
		return err
	}
	if err := create("trigram"); err != nil {
		// 老版本 SQLite 没有 trigram：退回 unicode61，中文只能靠 LIKE 兜底。
		if err2 := create("unicode61 remove_diacritics 2"); err2 != nil {
			return err2
		}
		x.ftsTable = "notes_fts_u61"
	}
	return nil
}

// Close 关闭数据库。
func (x *Index) Close() error { return x.db.Close() }

func (x *Index) remove(id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	_, _ = x.db.Exec(`DELETE FROM notes_fts WHERE id = ?`, id)
	_, _ = x.db.Exec(`DELETE FROM note_cache WHERE id = ?`, id)
}

func (x *Index) upsert(n *Note, mtime int64) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	tags := strings.Join(n.Tags, " ")
	_, err := x.db.Exec(`INSERT INTO note_cache(id, title, body, tags, updated, mtime) VALUES(?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET title=excluded.title, body=excluded.body, tags=excluded.tags,
		updated=excluded.updated, mtime=excluded.mtime`,
		n.ID, EffectiveTitle(n.Title, n.Content), n.Content, tags, n.Updated.Format(time.RFC3339), mtime)
	if err != nil {
		return err
	}
	if _, err := x.db.Exec(`DELETE FROM notes_fts WHERE id = ?`, n.ID); err != nil {
		return err
	}
	_, err = x.db.Exec(`INSERT INTO notes_fts(id, title, body, tags) VALUES(?,?,?,?)`,
		n.ID, EffectiveTitle(n.Title, n.Content), n.Content, tags)
	return err
}

func (x *Index) indexedMtimes() map[string]int64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := map[string]int64{}
	rows, err := x.db.Query(`SELECT id, mtime FROM note_cache`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var m int64
		if err := rows.Scan(&id, &m); err == nil {
			out[id] = m
		}
	}
	return out
}

// indexNote 在写入单篇后增量更新索引。
func (s *Store) indexNote(n *Note, modTime time.Time) error {
	return s.idx.upsert(n, modTime.UnixNano())
}

// syncIndexLocked 以磁盘为准全量对账（扫描扁平的 /data/notes）：mtime 变了的重建，消失的清掉。
func (s *Store) syncIndexLocked() error {
	known := s.idx.indexedMtimes()
	seen := map[string]bool{}
	var firstErr error
	entries, err := os.ReadDir(filepath.Join(s.Root, NotesDirName))
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), ".md")
			if !isSnowID(id) {
				continue
			}
			seen[id] = true
			info, err := e.Info()
			if err != nil {
				continue
			}
			if m, ok := known[id]; ok && m == info.ModTime().UnixNano() {
				continue
			}
			raw, err := os.ReadFile(s.notePath(id))
			if err != nil {
				continue
			}
			n := parseFile(id, raw, info.ModTime())
			if err := s.idx.upsert(n, info.ModTime().UnixNano()); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	for id := range known {
		if !seen[id] {
			s.idx.remove(id)
		}
	}
	return firstErr
}

// Reindex 强制全量重建索引。
func (s *Store) Reindex() error {
	x := s.idx
	x.mu.Lock()
	if _, err := x.db.Exec(`DELETE FROM notes_fts`); err != nil {
		x.mu.Unlock()
		return err
	}
	if _, err := x.db.Exec(`DELETE FROM note_cache`); err != nil {
		x.mu.Unlock()
		return err
	}
	x.mu.Unlock()
	return s.syncIndexLocked()
}

// SearchHit 是搜索结果。
type SearchHit struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Dir     string    `json:"dir"`
	Updated time.Time `json:"updated"`
	Snippet string    `json:"snippet"`
}

// folderOf 返回笔记所在目录（带读锁，找不到兜底 inbox）。
func (s *Store) folderOf(id string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.mf == nil {
		return "inbox"
	}
	return s.mf.folderFor(id)
}

// Search 用 FTS5 搜索；查询短于 3 字符时退回 LIKE（trigram 索引匹配不了 1~2 字）。
func (s *Store) Search(q string, limit int) ([]SearchHit, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []SearchHit{}, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	out := make([]SearchHit, 0)

	if utf8.RuneCountInString(q) >= 3 {
		phrase := `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
		rows, err := s.idx.db.Query(`
			SELECT c.id, c.title, c.updated, snippet(notes_fts, 2, '<mark>', '</mark>', '…', 12)
			FROM notes_fts JOIN note_cache c ON c.id = notes_fts.id
			WHERE notes_fts MATCH ? ORDER BY notes_fts.rank LIMIT ?`, phrase, limit)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var id, title, updated, snippet string
				if err := rows.Scan(&id, &title, &updated, &snippet); err != nil {
					continue
				}
				t, _ := time.Parse(time.RFC3339, updated)
				out = append(out, SearchHit{ID: id, Title: title, Dir: s.folderOf(id), Updated: t, Snippet: snippet})
			}
			if len(out) > 0 {
				return out, nil
			}
		}
	}

	like := "%" + q + "%"
	rows, err := s.idx.db.Query(`SELECT id, title, updated FROM note_cache
		WHERE title LIKE ? OR body LIKE ? OR tags LIKE ?
		ORDER BY updated DESC LIMIT ?`, like, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, updated string
		if err := rows.Scan(&id, &title, &updated); err != nil {
			continue
		}
		t, _ := time.Parse(time.RFC3339, updated)
		out = append(out, SearchHit{ID: id, Title: title, Dir: s.folderOf(id), Updated: t, Snippet: ""})
	}
	return out, nil
}

/* ---------------- list / tree / tags ---------------- */

// AllNoteMeta 返回全部笔记的元信息（按 updated 倒序），Dir 取 manifest 里的目录。
func (s *Store) AllNoteMeta() []NoteMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]NoteMeta, 0)
	entries, err := os.ReadDir(filepath.Join(s.Root, NotesDirName))
	if err != nil {
		return out
	}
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
		raw, err := os.ReadFile(s.notePath(id))
		if err != nil {
			continue
		}
		n := parseFile(id, raw, info.ModTime())
		n.Dir = s.mf.folderFor(id)
		out = append(out, n.Meta())
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Updated.Equal(out[j].Updated) {
			return out[i].Updated.After(out[j].Updated)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// TreeNode 是目录树节点。
type TreeNode struct {
	Path  string      `json:"path"`
	Name  string      `json:"name"`
	Count int         `json:"total"`
	Dirs  []*TreeNode `json:"dirs"`
	Notes []NoteMeta  `json:"notes"`
}

// BuildTree 按 manifest 的目录树与自定义顺序构建左侧目录树（顶层固定为 inbox、notes）。
// tag / q 为空时不过滤；过滤后仍保留目录结构，计数为命中的笔记数。
func (s *Store) BuildTree(tag, q string) []*TreeNode {
	metas := s.AllNoteMeta()
	tag = strings.TrimSpace(strings.TrimPrefix(tag, "#"))
	q = strings.ToLower(strings.TrimSpace(q))
	byID := make(map[string]NoteMeta, len(metas))
	for _, m := range metas {
		if tag != "" {
			ok := false
			for _, t := range m.Tags {
				if t == tag {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(m.Title), q) {
				// 标题没命中时，需要全文才能判断——交给索引
				hit := false
				rows, err := s.idx.db.Query(`SELECT 1 FROM note_cache WHERE id = ? AND (body LIKE ? OR tags LIKE ?) LIMIT 1`,
					m.ID, "%"+q+"%", "%"+q+"%")
				if err == nil {
					hit = rows.Next()
					rows.Close()
				}
				if !hit {
					continue
				}
			}
		}
		byID[m.ID] = m
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	var build func(path string) *TreeNode
	build = func(path string) *TreeNode {
		e, ok := s.mf.Folders[path]
		if !ok {
			return nil
		}
		node := &TreeNode{Path: path, Name: baseOf(path), Dirs: []*TreeNode{}, Notes: []NoteMeta{}}
		for _, id := range e.Notes {
			if m, ok := byID[id]; ok {
				node.Notes = append(node.Notes, m)
			}
		}
		for _, c := range e.Dirs {
			if dirOf(c) != path {
				continue
			}
			if child := build(c); child != nil {
				node.Dirs = append(node.Dirs, child)
			}
		}
		return node
	}
	top := make([]*TreeNode, 0, 2)
	for _, r := range []string{"inbox", "notes"} {
		if n := build(r); n != nil {
			top = append(top, n)
		}
	}
	var count func(n *TreeNode) int
	count = func(n *TreeNode) int {
		total := len(n.Notes)
		for _, d := range n.Dirs {
			total += count(d)
		}
		n.Count = total
		return total
	}
	for _, r := range top {
		count(r)
	}
	return top
}

// TagCount 是标签计数。
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// Tags 统计标签（front matter ∪ 正文 #tag）。
func (s *Store) Tags() []TagCount {
	counts := map[string]int{}
	for _, m := range s.AllNoteMeta() {
		for _, t := range m.Tags {
			counts[t]++
		}
	}
	out := make([]TagCount, 0, len(counts))
	for t, c := range counts {
		out = append(out, TagCount{Tag: t, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Tag < out[j].Tag
	})
	return out
}

// Querier 供 API 层直接访问索引（例如搜索片段），这里只暴露需要的部分。
type Querier interface {
	Close() error
}

/* ---------------- UI prefs ---------------- */

// ReadUI 读 /data/.ui.json，不存在时返回 {}。
func (s *Store) ReadUI() ([]byte, error) {
	p := filepath.Join(s.Root, UIDirName)
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return []byte("{}"), nil
		}
		return nil, err
	}
	return b, nil
}

// WriteUI 原子写 /data/.ui.json。
func (s *Store) WriteUI(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeAtomic(filepath.Join(s.Root, UIDirName), data)
}
