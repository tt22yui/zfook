export interface NoteMeta {
  id: string
  /** manifest 里所属的目录路径：'root'（根级）或 'root/xxx' / 'root/xxx/yyy' */
  dir: string
  title: string
  tags: string[]
  created: string
  updated: string
  deletedAt?: string
  words: number
}

export interface Note {
  id: string
  /** 所属目录路径（草稿态是目标目录） */
  dir: string
  /** 笔记标题（独立字段，存在 front matter；空标题保存时由正文首行前 30 字回填） */
  title: string
  content: string
  tags: string[]
  created: string
  updated: string
  deletedAt?: string
  /** 仅前端本地草稿使用：尚未落盘 */
  draft?: boolean
}

export interface TreeNode {
  /** 完整路径：'root' 或 'root/xxx'；root 这一行不渲染 */
  path: string
  name: string
  total: number
  dirs: TreeNode[]
  notes: NoteMeta[]
}

/**
 * GET /api/tree 响应：整棵树是单个 root 节点。
 * 前端拆成 state.roots = root.dirs（可见顶层目录）与 state.rootNotes = root.notes（根级笔记）。
 */
export interface TreeResponse {
  root: TreeNode
}

export interface TrashItem extends NoteMeta {
  daysLeft: number
}

export interface SearchHit {
  id: string
  title: string
  dir: string
  updated: string
  /** 已转义 HTML、仅保留 <mark> 的安全片段；正文无命中时为空字符串 */
  snippet: string
}

/** GET /api/search 响应：items 为当前页命中，total 为命中总数（不受 limit 限制） */
export interface SearchResponse {
  items: SearchHit[]
  total: number
}

export type ThemePref = 'auto' | 'dark' | 'light'

export interface Prefs {
  theme: ThemePref
  autosaveMin: number
  collapsed: Record<string, boolean>
  selected: string | null
  dir: string
  /** 桌面端左侧栏是否收起（默认展开 false；窄屏抽屉仍用 state.railOpen） */
  railCollapsed?: boolean
}
