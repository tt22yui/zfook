export interface NoteMeta {
  id: string
  /** manifest 里所属的目录路径，如 inbox / notes/技术 */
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
  path: string
  name: string
  total: number
  dirs: TreeNode[]
  notes: NoteMeta[]
}

export interface TagCount {
  tag: string
  count: number
}

export interface TrashItem extends NoteMeta {
  daysLeft: number
}

export interface SearchHit {
  id: string
  title: string
  dir: string
  updated: string
  snippet: string
}

export type ThemePref = 'auto' | 'dark' | 'light'

export interface Prefs {
  theme: ThemePref
  autosaveMin: number
  collapsed: Record<string, boolean>
  selected: string | null
  dir: string
  tag: string | null
}
