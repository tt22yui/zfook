import { nextTick, reactive } from 'vue'
import { api } from './api'
import type { Note, NoteMeta, Prefs, ThemePref, TrashItem, TreeNode } from './types'
import { deriveTitle, effectiveTitle, hhmm, safeFileName, titleOf } from './lib/utils'
import { renderDoc } from './lib/markdown'
import { isBgBusy, showAttn } from './lib/importBg'

export interface EditorApi {
  getValue(): string
  setValue(v: string): void
  focus(): void
  /** 解除静默锁定（只读 → 可编辑），并把焦点交给编辑区 */
  unlock(): void
  runAction(kind: string, arg?: { rows: number; cols: number }): void
  setTheme(theme: 'dark' | 'light'): void
}

/**
 * 顶层容器目录的路径。它是真实存在的目录（manifest 里的 Folders['root']），
 * 但界面上不渲染成树行：所有顶层目录与根级笔记直接平铺展示。
 * 根级笔记的 dir 就是 'root'；其它目录一律 'root/xxx'。
 */
export const ROOT_DIR = 'root'

/** 根目录在界面上的统一叫法（displayDir 的唯一口径） */
export const ROOT_LABEL = '根目录'

const DEFAULT_PREFS: Prefs = {
  theme: 'dark',
  autosaveMin: 5,
  collapsed: {},
  selected: null,
  dir: ROOT_DIR,
  railCollapsed: false,
}

export const state = reactive({
  ready: false,
  roots: [] as TreeNode[],
  /** 根级笔记（有序），= API 树里 root.notes */
  rootNotes: [] as NoteMeta[],
  /** 整棵树的笔记数（含所有子目录），= API 树里 root.total */
  rootTotal: 0,
  trash: [] as TrashItem[],
  prefs: { ...DEFAULT_PREFS } as Prefs,
  view: 'editor' as 'editor' | 'trash',
  selected: null as string | null,
  note: null as Note | null,
  /** 源码模式：编辑区切换为可直接编辑的 Markdown 纯文本（取代旧的只读预览） */
  sourceMode: false,
  /** 当前正在就地新建子目录的父目录路径（null 表示没有打开输入行） */
  newDirParent: null as string | null,
  /** 当前正在就地重命名的目录路径（null 表示没有打开重命名输入行） */
  renamingDir: null as string | null,
  dirty: false,
  saveState: 'saved' as 'saved' | 'dirty' | 'saving' | 'empty',
  saveText: '已保存',
  /** 编辑器当前是否处于静默锁定（只读）态：由 Editor.vue 同步，顶栏据此把「已保存」显示成「只读」 */
  editorLocked: false,
  railOpen: false,
  /** 拖拽落位后的短暂高亮 key（'n:<id>' / 'd:<path>'）：落位动画用 */
  movedKey: '',
  movedAt: 0,
  /** 正在播放删除过渡动画的树行 key（'n:<id>' / 'd:<path>'） */
  leavingKeys: {} as Record<string, boolean>,
  /** 当前笔记被删除时的编辑区淡出态 */
  editorLeaving: false,
  railSearch: '',
  docVersion: 0,
  toast: { show: false, msg: '', action: '', fn: null as null | (() => void) },
  confirm: { show: false, text: '', label: '删除', fn: null as null | (() => void) },
  settingsOpen: false,
  aboutOpen: false,
  paletteOpen: false,
  importOpen: false,
  /** 正在清理未引用图片（设置里「手动清理」按钮的 loading 态） */
  cleaningAttachments: false,
  dirInputNonce: 0,
  printHTML: '',
  ctxMenu: {
    show: false,
    x: 0,
    y: 0,
    kind: 'note' as 'note' | 'dir',
    id: '',
    dir: '',
    title: '',
    path: '',
    isRoot: false,
  },
  /** 编辑器内右键菜单（超链接 / 图片 / 表格等）：由 Editor.vue 直接管理 */
  edMenu: {
    show: false,
    x: 0,
    y: 0,
    kind: '' as '' | 'link' | 'image' | 'table',
    href: '',
    src: '',
    alt: '',
    /** 表格右键时命中的单元格（行/列号 0 起，含 thead 行） */
    row: -1,
    col: -1,
  },
  version: '0.2.8',
})

/* ---------------- editor binding ---------------- */

let editorApi: EditorApi | null = null
export function bindEditor(apiObj: EditorApi | null) {
  editorApi = apiObj
}
export function editor() {
  return editorApi
}

/* ---------------- timers ---------------- */

let saveTimer: ReturnType<typeof setInterval> | undefined
let toastTimer: ReturnType<typeof setTimeout> | undefined
let uiSaveTimer: ReturnType<typeof setTimeout> | undefined
let treeSeq = 0

/**
 * 上一次「离开页面」触发的 flush 时间戳。
 * beforeunload / pagehide / visibilitychange(hidden) 会在几十毫秒内连着触发，
 * 若不拦一下，草稿会被 POST 多次 —— 服务端就会多建出重复笔记（POST 不幂等）。
 * 只拦请求，不拦待存日志的写入（那个是同步且幂等的）。
 */
let lastLeaveFlushAt = 0
const LEAVE_FLUSH_WINDOW_MS = 900

/** 有任何本地输入就把去重窗口作废，保证下一次离开一定真的发请求 */
function markLocalEdit() {
  lastLeaveFlushAt = 0
}

/* ---------------- 本地待存日志（卸载 / 保存失败时的兜底） ---------------- */

const PENDING_KEY = 'zfook.pending.v1'

/** 存在 localStorage 里的「还没确认落盘」的一份编辑，下次启动时尝试补写 */
interface PendingNote {
  id: string
  draft: boolean
  dir: string
  content: string
  title: string
  tags: string[]
  /** 写入时刻（epoch 毫秒）。用来判断「日志比某次请求发出的时间更新」= 内容不可能是那份旧快照 */
  savedAt: number
}

function sameTags(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false
  }
  return true
}

/** 把 savedAt 归一成 epoch 毫秒（兼容早期版本写进去的 ISO 字符串，读不出来给 0） */
function readSavedAt(v: unknown): number {
  if (typeof v === 'number' && isFinite(v)) return v
  if (typeof v === 'string' && v) {
    const t = Date.parse(v)
    return isFinite(t) ? t : 0
  }
  return 0
}

/** 读待存日志；内容损坏或结构不对时返回 null */
function readPending(): PendingNote | null {
  try {
    const raw = localStorage.getItem(PENDING_KEY)
    if (!raw) return null
    const p = JSON.parse(raw)
    if (!p || typeof p !== 'object' || typeof p.content !== 'string') return null
    return {
      id: typeof p.id === 'string' ? p.id : '',
      draft: !!p.draft,
      dir: typeof p.dir === 'string' ? p.dir : ROOT_DIR,
      content: p.content,
      title: typeof p.title === 'string' ? p.title : '',
      tags: Array.isArray(p.tags) ? p.tags.filter((t: unknown): t is string => typeof t === 'string') : [],
      savedAt: readSavedAt(p.savedAt),
    }
  } catch {
    return null
  }
}

function writePending(p: PendingNote) {
  try {
    localStorage.setItem(PENDING_KEY, JSON.stringify(p))
  } catch {
    /* 隐私模式 / 配额满：兜底失败不影响主流程 */
  }
}

function clearPending() {
  try {
    localStorage.removeItem(PENDING_KEY)
  } catch {
    /* ignore */
  }
}

/** 只有当待存日志仍然等于「刚保存成功的那份快照」时才清除，避免误清保存期间的新输入 */
function clearPendingIf(id: string, content: string, title: string, tags: string[]) {
  const cur = readPending()
  if (!cur) return
  if (cur.id !== id || cur.content !== content || cur.title !== title || !sameTags(cur.tags, tags)) return
  clearPending()
}

/**
 * 草稿已经落盘（变成真笔记）时调用：任何残留的「草稿」日志都过期了，一律清掉。
 * 否则下次启动 recoverPendingLocal 会照它再建一篇重复笔记
 * （草稿创建失败过一次、之后又保存成功时就会残留）。
 */
function clearPendingForDraft() {
  const cur = readPending()
  if (!cur || !cur.draft) return
  clearPending()
}

/* ---------------- toast / confirm ---------------- */

export function toast(msg: string, action = '', fn?: () => void) {
  state.toast.msg = msg
  state.toast.action = action
  state.toast.fn = fn || null
  state.toast.show = true
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => {
    state.toast.show = false
    state.toast.fn = null
  }, action ? 5000 : 2400)
}

export function runToastAction() {
  const fn = state.toast.fn
  state.toast.show = false
  state.toast.fn = null
  clearTimeout(toastTimer)
  if (fn) fn()
}

export function askConfirm(text: string, label: string, fn: () => void) {
  state.confirm.text = text
  state.confirm.label = label
  state.confirm.fn = fn
  state.confirm.show = true
}

export function closeConfirm() {
  state.confirm.show = false
  state.confirm.fn = null
}

export function runConfirm() {
  const fn = state.confirm.fn
  state.confirm.show = false
  state.confirm.fn = null
  if (fn) fn()
}

/* ---------------- theme / prefs ---------------- */

const darkMQ = typeof window !== 'undefined' && window.matchMedia ? window.matchMedia('(prefers-color-scheme: dark)') : null

/** 把偏好（含 auto）解析成实际生效的深浅色 */
export function resolvedTheme(): 'dark' | 'light' {
  const t = state.prefs.theme
  if (t === 'light' || t === 'dark') return t
  return darkMQ?.matches ? 'dark' : 'light'
}

export function applyTheme() {
  document.documentElement.setAttribute('data-theme', resolvedTheme())
}

function onSystemThemeChange() {
  if (state.prefs.theme !== 'auto') return
  applyTheme()
  editorApi?.setTheme(resolvedTheme())
}

if (darkMQ) {
  if (darkMQ.addEventListener) darkMQ.addEventListener('change', onSystemThemeChange)
  else if ((darkMQ as any).addListener) (darkMQ as any).addListener(onSystemThemeChange)
}

export function persistPrefs() {
  const data = { v: 1, ...state.prefs }
  try {
    localStorage.setItem('zfook.ui.v1', JSON.stringify(data))
  } catch {
    /* ignore */
  }
  clearTimeout(uiSaveTimer)
  uiSaveTimer = setTimeout(() => {
    api.putUI({ ...state.prefs }).catch(() => {})
  }, 250)
}

export function setTheme(t: ThemePref) {
  state.prefs.theme = t
  applyTheme()
  editorApi?.setTheme(resolvedTheme())
  persistPrefs()
}

export function toggleTheme() {
  setTheme(resolvedTheme() === 'dark' ? 'light' : 'dark')
}

export function setAutosave(min: number) {
  state.prefs.autosaveMin = min || 5
  scheduleAutosave()
  persistPrefs()
  toast(`每 ${state.prefs.autosaveMin} 分钟自动保存`)
}

export function scheduleAutosave() {
  clearInterval(saveTimer)
  const ms = Math.max(1, state.prefs.autosaveMin || 5) * 60000
  saveTimer = setInterval(() => {
    if (state.dirty || hasPendingEdit()) void commit()
  }, ms)
}

/** 编辑器里是否已有尚未反映进 state.note.content 的输入（Vditor 回调有防抖） */
export function hasPendingEdit(): boolean {
  const n = state.note
  if (!n || !editorApi) return false
  try {
    return editorApi.getValue() !== n.content
  } catch {
    return false
  }
}

/* ---------------- boot ---------------- */

export async function boot() {
  let ui: Partial<Prefs> | null = null
  try {
    ui = await api.getUI()
  } catch {
    ui = null
  }
  if (!ui || typeof ui !== 'object' || Object.keys(ui).length === 0) {
    try {
      ui = JSON.parse(localStorage.getItem('zfook.ui.v1') || 'null')
    } catch {
      ui = null
    }
  }
  const merged: Prefs = { ...DEFAULT_PREFS, ...(ui || {}) } as Prefs
  // 老的 .ui.json 里还留着已移除的 tag 字段：读进来就丢掉，别让 persistPrefs 再把它写回去
  delete (merged as unknown as Record<string, unknown>).tag
  if (!merged.collapsed || typeof merged.collapsed !== 'object') merged.collapsed = {}
  if (merged.autosaveMin !== 1 && merged.autosaveMin !== 5 && merged.autosaveMin !== 10 && merged.autosaveMin !== 30) {
    merged.autosaveMin = 5
  }
  if (merged.theme !== 'light' && merged.theme !== 'dark' && merged.theme !== 'auto') merged.theme = 'dark'
  state.prefs = merged
  applyTheme()

  api
    .health()
    .then((h) => {
      if (h?.version) state.version = h.version
    })
    .catch(() => {})

  // 上次没落盘的编辑（关页面 / 保存失败）先补写，再拉数据；失败也不阻塞启动
  try {
    await recoverPendingLocal()
  } catch {
    /* 兜底：recoverPendingLocal 自己已 catch，这里防御性再包一层 */
  }

  // 初始刷新任何一项失败都不能让整个应用停在白屏（ready 永远为 false）
  await Promise.all([
    refreshTree().catch(() => {
      toast('目录加载失败，稍后重试')
    }),
    refreshTrash().catch(() => {}),
  ])
  // 树到手之后校正本地偏好：旧 prefs.dir='inbox' 之类已不存在的路径归一化到 root/inbox 或 root
  applyPrefsToTree()
  if (state.prefs.selected) {
    try {
      await openNote(state.prefs.selected, true)
    } catch {
      state.prefs.selected = null
      persistPrefs()
    }
  }
  scheduleAutosave()
  state.ready = true
}

/**
 * 把本地待存日志补写回服务端（上一次关闭页面或保存失败时留下的那份编辑）。
 * 成功则清日志并提示；失败保留日志、静默（不打扰启动流程）。
 */
export async function recoverPendingLocal(): Promise<void> {
  const pending = readPending()
  if (!pending) return
  try {
    if (pending.draft) {
      if (!pending.content.trim()) {
        clearPending()
        return
      }
      const dir = pending.dir || ROOT_DIR
      // 上一次卸载时草稿是 POST，结果可能"未知"：服务端其实已经建档，只是响应被浏览器掐断。
      // 这种情况下不能再建一篇 —— 先按内容在目标目录里找一遍，命中就只清日志。
      if (await draftAlreadySaved(pending, dir)) {
        clearPending()
        return
      }
      await api.createNote(dir, pending.content, pending.tags, pending.title)
      clearPending()
      toast('已恢复上次未保存的编辑')
      return
    }
    if (!pending.id) {
      clearPending()
      return
    }
    let remote: Note
    try {
      remote = await api.getNote(pending.id)
    } catch (e: any) {
      // 笔记已经被删掉（回收站 / 彻底删除）：这份日志没有可恢复的对象了
      if (e?.status === 404) clearPending()
      return
    }
    const same =
      (remote.content || '') === pending.content &&
      (remote.title || '') === pending.title &&
      sameTags(remote.tags || [], pending.tags)
    if (same) {
      clearPending()
      return
    }
    await api.updateNote(pending.id, pending.content, pending.tags, pending.title)
    clearPending()
    toast('已恢复上次未保存的编辑')
  } catch {
    /* 任何失败（网络 / 5xx / 超时）都保留日志，下次再试 */
  }
}

/**
 * 目标目录里是否已经存在一篇「和这份草稿一模一样」的笔记。
 * 先按标题把候选筛出来（服务端建档时标题是 effectiveTitle(标题, 正文)），
 * 再逐篇拉正文做逐字比对；标题对不上但正文完全相同的情况认不出来，
 * 此时宁可再建一篇也不丢内容（标题极端到不同步才会走到）。
 */
async function draftAlreadySaved(p: PendingNote, dir: string): Promise<boolean> {
  const wantTitle = effectiveTitle(p.title, p.content)
  const derived = deriveTitle(p.content)
  let metas: NoteMeta[] = []
  try {
    metas = await api.listNotes({ dir, limit: 500 })
  } catch {
    return false
  }
  for (const m of metas) {
    const t = m.title || ''
    if (t !== wantTitle && t !== derived) continue
    try {
      const n = await api.getNote(m.id)
      if ((n.content || '') === p.content) return true
    } catch {
      /* 单篇读不到就跳过，不影响最后建档案 */
    }
  }
  return false
}

/* ---------------- data refresh ---------------- */

export async function refreshTree() {
  const seq = ++treeSeq
  const root = await api.tree(state.railSearch.trim())
  if (seq !== treeSeq) return
  // 服务端树是单根形态：root 节点自身不渲染，它的 dirs 就是原本的顶层目录列表
  state.roots = root?.dirs || []
  state.rootNotes = root?.notes || []
  state.rootTotal = root?.total || 0
}

export async function refreshTrash() {
  state.trash = await api.trash()
}

/* ---------------- tree helpers ---------------- */

/**
 * 目录路径的唯一展示口径：'root' → 「根目录」，'root/x' → 'x'，其它（无法识别的旧值）原样返回。
 * 界面文案里不要直接拼接 path，一律过这个函数。
 */
export function displayDir(p: string): string {
  const v = (p || '').trim()
  if (!v || v === ROOT_DIR) return ROOT_LABEL
  if (v.startsWith(ROOT_DIR + '/')) return v.slice(ROOT_DIR.length + 1)
  return v
}

/**
 * 把（可能来自旧版本的）prefs.dir 归一成当前树里真实存在的目录路径。
 * 旧值 'inbox' 若对应的 'root/inbox' 还在 → 采用（更贴近用户"我原来在 inbox"的心智），
 * 否则一律回落到根目录。
 */
export function normPrefDir(p: string, dirs: string[] = allDirPaths()): string {
  const v = (p || '').trim()
  if (!v || v === ROOT_DIR) return ROOT_DIR
  if (v.startsWith(ROOT_DIR + '/')) return dirs.includes(v) ? v : ROOT_DIR
  const legacy = ROOT_DIR + '/' + v
  return dirs.includes(legacy) ? legacy : ROOT_DIR
}

/** 把旧 prefs.collapsed 的无前缀键映射到 root/... 开头的现存目录（映射不到就丢弃） */
function normCollapsedKeys(src: Record<string, boolean>, dirs: string[]): Record<string, boolean> {
  const out: Record<string, boolean> = {}
  Object.keys(src).forEach((k) => {
    if (k === ROOT_DIR || k.startsWith(ROOT_DIR + '/')) {
      if (dirs.includes(k)) out[k] = src[k]
      return
    }
    const legacy = ROOT_DIR + '/' + k
    if (dirs.includes(legacy)) out[legacy] = src[k]
  })
  return out
}

/**
 * 树拉到之后校正本地偏好（boot 时序：refreshTree → applyPrefsToTree → ready）。
 * 旧 localStorage 里的 prefs.dir='inbox' 在这里被映射成 root/inbox 或 root，
 * 之后界面不会再请求一个不存在的目录。返回是否有改动（有才回写）。
 */
export function applyPrefsToTree(): boolean {
  const dirs = allDirPaths()
  const before = JSON.stringify({ dir: state.prefs.dir, collapsed: state.prefs.collapsed })
  state.prefs.dir = normPrefDir(state.prefs.dir, dirs)
  state.prefs.collapsed = normCollapsedKeys(state.prefs.collapsed || {}, dirs)
  expandPath(state.prefs.dir)
  const after = JSON.stringify({ dir: state.prefs.dir, collapsed: state.prefs.collapsed })
  if (after === before) return false
  persistPrefs()
  return true
}

export function expandPath(dir: string) {
  const segs = dir.split('/').filter(Boolean)
  segs.forEach((_, i) => {
    state.prefs.collapsed[segs.slice(0, i + 1).join('/')] = false
  })
}

export function allDirPaths(roots: TreeNode[] = state.roots): string[] {
  const out: string[] = []
  const walk = (list: TreeNode[]) => {
    list.forEach((n) => {
      out.push(n.path)
      walk(n.dirs)
    })
  }
  walk(roots)
  return out
}

/** 折叠目录时连同所有子目录一并折叠（展开父级后子级仍保持折叠态，不会整棵子树突然弹开） */
function collapseSubtree(node: TreeNode) {
  for (const d of node.dirs) {
    state.prefs.collapsed[d.path] = true
    collapseSubtree(d)
  }
}

export function toggleDir(path: string) {
  const next = !state.prefs.collapsed[path]
  state.prefs.collapsed[path] = next
  if (next) {
    const node = findTreeNode(state.roots, path)
    if (node) collapseSubtree(node)
  }
  persistPrefs()
}

/**
 * 聚焦当前笔记：清掉侧栏筛选（若在筛选态）→ 展开笔记所在目录的所有上级 →
 * 把当前笔记（没有打开笔记时退到选中目录）滚动到可视区并短暂高亮。
 */
export async function focusCurrentNote() {
  const note = state.note && !state.note.draft ? state.note : null
  const targetId = note?.id || state.selected || ''
  if (state.railSearch.trim()) {
    state.railSearch = ''
    await refreshTree().catch(() => {})
  }
  // 目录路径：优先当前笔记，其次选中目录（state.selected 指向的笔记所在目录）
  let dir = note?.dir || ''
  if (!dir && targetId) {
    const hit = flattenNotes(state.roots).find((n) => n.id === targetId)
    if (hit) dir = hit.dir || ROOT_DIR
  }
  if (!dir) dir = state.prefs.dir || ROOT_DIR
  expandPath(dir)
  if (dir) state.prefs.collapsed[dir] = false
  persistPrefs()
  await nextTick()
  await nextTick()
  const tree = document.getElementById('tree')
  if (!tree) return
  let el: HTMLElement | null = null
  if (note || targetId) {
    el = tree.querySelector<HTMLElement>(`.tree-note[data-id="${CSS.escape(targetId)}"]`)
  }
  if (!el && dir) el = tree.querySelector<HTMLElement>(`.tree-dir[data-dir="${CSS.escape(dir)}"]`)
  if (!el) return
  el.scrollIntoView({ block: 'center', behavior: 'smooth' })
  el.classList.remove('focus-flash')
  // 强制回流重新触发一次高亮动画
  void el.offsetWidth
  el.classList.add('focus-flash')
  window.setTimeout(() => el?.classList.remove('focus-flash'), 1100)
}

/**
 * 选中目录：只设置选中目录并把视图切回编辑区。
 * 注意这里「不动 collapsed」：目录行的展开 / 收起由 NoteTree 在 click 里另调 toggleDir
 * （点行 = 选中 + 开合；点 caret = 只开合不改选中），展开状态照旧持久化。
 */
export function selectDir(path: string) {
  state.prefs.dir = path
  // 只选中目录：清掉笔记行的高亮（编辑区仍保留当前打开的笔记）
  state.selected = null
  if (state.view === 'trash') {
    state.view = 'editor'
  }
  persistPrefs()
}

/** 收起全部：所有目录置为折叠 */
export function foldAll() {
  allDirPaths().forEach((p) => {
    state.prefs.collapsed[p] = true
  })
  cancelNewDir()
  persistPrefs()
}

/** 展开全部：所有目录展开 */
export function unfoldAll() {
  allDirPaths().forEach((p) => {
    state.prefs.collapsed[p] = false
  })
  persistPrefs()
}

/** 在指定目录下就地新建子目录：展开该目录并清掉旧输入行，由 NoteTree 渲染输入框 */
export function startNewDir(parent: string) {
  const base = (parent || '').trim().replace(/^\/+|\/+$/g, '')
  if (!base) return
  state.newDirParent = base
  expandPath(base)
  state.prefs.collapsed[base] = false
  persistPrefs()
}

/** 关闭就地新建子目录输入行 */
export function cancelNewDir() {
  state.newDirParent = null
}

export function openDirInput() {
  if (state.view === 'trash') {
    state.view = 'editor'
    state.sourceMode = false
  }
  cancelNewDir()
  state.dirInputNonce++
}

/* ---------------- 树本地变更（拖拽乐观更新 / 删除过渡） ---------------- */

/** 删除过渡时长（树行收起 / 编辑区淡出），随后才发删除请求 */
const LEAVE_MS = 170

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => window.setTimeout(resolve, ms))
}

/** 拖拽落位后的瞬时高亮 + 轻微弹入（retrigger） */
function markMoved(key: string) {
  state.movedKey = ''
  state.movedAt = Date.now()
  window.setTimeout(() => {
    state.movedKey = key
  }, 0)
  const at = state.movedAt
  window.setTimeout(() => {
    if (state.movedAt === at && state.movedKey === key) state.movedKey = ''
  }, 1000)
}

/** 重算各目录节点 total（含整棵子树）与根级总数 */
function recountTree() {
  const count = (n: TreeNode): number => {
    n.total = n.notes.length + n.dirs.reduce((sum, d) => sum + count(d), 0)
    return n.total
  }
  state.roots.forEach(count)
  state.rootTotal = state.rootNotes.length + state.roots.reduce((sum, d) => sum + d.total, 0)
}

/** 从树里摘下一篇笔记（返回它原来的位置，用于失败时回滚 / 计算） */
function takeNoteLocal(id: string): { note: NoteMeta; dir: string; index: number } | null {
  const take = (list: NoteMeta[], dir: string) => {
    const i = list.findIndex((n) => n.id === id)
    if (i < 0) return null
    const [note] = list.splice(i, 1)
    return { note, dir, index: i }
  }
  const fromRoot = take(state.rootNotes, ROOT_DIR)
  if (fromRoot) return fromRoot
  let hit: { note: NoteMeta; dir: string; index: number } | null = null
  const walk = (list: TreeNode[]) => {
    for (const d of list) {
      if (hit) return
      hit = take(d.notes, d.path)
      if (hit) return
      walk(d.dirs)
    }
  }
  walk(state.roots)
  return hit
}

/** 把笔记插进目标目录的指定下标（目标目录不存在返回 false） */
function insertNoteLocal(dir: string, note: NoteMeta, index: number): boolean {
  const target = dir === ROOT_DIR ? state.rootNotes : findTreeNode(state.roots, dir)?.notes
  if (!target) return false
  const i = Math.max(0, Math.min(index, target.length))
  note.dir = dir
  target.splice(i, 0, note)
  return true
}

/** 从树里摘下一个目录节点（返回原父目录 / 原下标 / 原路径） */
function takeDirLocal(path: string): { node: TreeNode; parent: string; index: number; oldPath: string } | null {
  const detach = (list: TreeNode[], parent: string) => {
    const i = list.findIndex((n) => n.path === path)
    if (i < 0) return null
    const [node] = list.splice(i, 1)
    return { node, parent, index: i, oldPath: path }
  }
  const fromRoots = detach(state.roots, ROOT_DIR)
  if (fromRoots) return fromRoots
  let hit: { node: TreeNode; parent: string; index: number; oldPath: string } | null = null
  const walk = (list: TreeNode[]) => {
    for (const d of list) {
      if (hit) return
      hit = detach(d.dirs, d.path)
      if (hit) return
      walk(d.dirs)
    }
  }
  walk(state.roots)
  return hit
}

/** 把树节点及其所有子孙的 path 前缀从 oldPrefix 改成 newPrefix */
function rewriteDirPaths(node: TreeNode, oldPrefix: string, newPrefix: string) {
  const rewrite = (n: TreeNode) => {
    n.path = mapDirPrefix(n.path, oldPrefix, newPrefix)
    n.dirs.forEach(rewrite)
  }
  rewrite(node)
}

/** 目录路径变更后，同步选中目录 / 笔记归属 / 折叠状态 / 正在编辑的目录 */
function remapDirState(oldPath: string, newPath: string) {
  if (oldPath === newPath) return
  state.prefs.dir = mapDirPrefix(state.prefs.dir, oldPath, newPath)
  if (state.note && state.note.dir) state.note.dir = mapDirPrefix(state.note.dir, oldPath, newPath)
  const next: Record<string, boolean> = {}
  Object.keys(state.prefs.collapsed).forEach((k) => {
    next[mapDirPrefix(k, oldPath, newPath)] = state.prefs.collapsed[k]
  })
  state.prefs.collapsed = next
  if (state.newDirParent) state.newDirParent = mapDirPrefix(state.newDirParent, oldPath, newPath)
  if (state.renamingDir) state.renamingDir = mapDirPrefix(state.renamingDir, oldPath, newPath)
  persistPrefs()
}

/** 把目录节点插进目标父目录的指定下标；父目录必须已存在于树里 */
function insertDirLocal(parent: string, node: TreeNode, index: number): boolean {
  const list = parent === ROOT_DIR ? state.roots : findTreeNode(state.roots, parent)?.dirs
  if (!list) return false
  const i = Math.max(0, Math.min(index, list.length))
  list.splice(i, 0, node)
  return true
}

/* ---------------- save state ---------------- */

function setSaved(d: Date | string) {
  state.dirty = false
  state.saveState = 'saved'
  state.saveText = '已保存 ' + hhmm(d)
}

export function onEditorInput(value: string) {
  const n = state.note
  if (!n) return
  // Vditor 的 input 回调有 ~800ms 延迟：保存（Ctrl+S/切走）之后它才带着同一份内容补报一次，
  // 不判等就会把刚存好的状态又标成「未保存」，离开页面时还会无谓重写一次。
  if (value === n.content) return
  n.content = value
  markLocalEdit()
  state.dirty = true
  state.saveState = 'dirty'
  state.saveText = '未保存 ' + hhmm(new Date())
}

/** 标题栏输入：写回 state.note.title；正文非空时标为未保存（空草稿只记标题、等正文落盘） */
export function onTitleInput(value: string) {
  const n = state.note
  if (!n) return
  n.title = value
  const content = editorApi ? editorApi.getValue() : n.content
  if (!content.trim()) return
  markLocalEdit()
  state.dirty = true
  state.saveState = 'dirty'
  state.saveText = '未保存 ' + hhmm(new Date())
}

/* ---------------- notes ---------------- */

export async function openNote(id: string, initial = false) {
  if (!initial) {
    if (state.dirty || hasPendingEdit()) {
      const ok = await commit()
      // 保存失败就别切走：否则当前笔记内存里的未保存正文会被 state.note 覆盖
      if (!ok) return
    }
  }
  const n = await api.getNote(id)
  state.note = { ...n, title: n.title || '', draft: false }
  state.selected = id
  state.view = 'editor'
  state.sourceMode = false
  state.newDirParent = null
  state.renamingDir = null
  const dir = n.dir || ROOT_DIR
  state.prefs.dir = dir
  state.prefs.selected = id
  expandPath(dir)
  setSaved(n.updated)
  state.docVersion++
  persistPrefs()
  // 打开已有笔记默认静默锁定（不自动聚焦）：点正文才进入编辑态
}

function nextTickFocus() {
  setTimeout(() => {
    if (!state.sourceMode) editorApi?.focus()
  }, 30)
}

let committing: Promise<boolean> | null = null

/**
 * 保存当前笔记，返回是否成功（true = 已落盘 / 无需保存；false = 失败，调用方应中止后续动作）。
 * 并发调用（例如失焦保存和切换笔记同时触发）串行化：等正在进行的保存结束，
 * 若已经落盘就不再重复写（草稿尤其不能重复创建）。
 */
export async function commit(keepalive = false): Promise<boolean> {
  if (committing) {
    const ok = await committing
    if (!state.note) return ok
    if (!state.dirty && !hasPendingEdit() && !state.note.draft) return true
    // 上一次保存在途失败、而且当前还是草稿：POST 的结果未知（服务端可能已经建档，
    // 只是响应被浏览器掐断）。这时候立刻自动重试只会再建一篇重复笔记，
    // 所以把重试交给下一次显式操作（继续输入 / Ctrl+S / 失焦 / 下次启动的兜底补写）。
    if (!ok && state.note.draft) return false
  }
  const p = doCommit(keepalive)
  committing = p
  try {
    return await p
  } finally {
    if (committing === p) committing = null
  }
}

/** 一次保存请求的快照（发出时的内容 + 发出时刻，用于判断失败时能否安全回写兜底日志） */
interface CommitSnapshot {
  content: string
  title: string
  tags: string[]
  /** 请求发出时刻（epoch 毫秒），在真正调用 api 之前一刻写入 */
  startedAt: number
}

/** 保存失败时的统一收尾：恢复 dirty 状态（否则之后所有保存前置判断都会跳过）、提示、写兜底日志 */
function failCommit(n: Note, snapshot: CommitSnapshot, e: unknown) {
  if (state.note === n) {
    state.dirty = true
    state.saveState = 'dirty'
    state.saveText = '未保存 ' + hhmm(new Date())
  }
  toast('保存失败：' + ((e as any)?.message || e))
  // 请求在途期间 flushOnLeave 可能已经写进一份「更新的」待存日志
  //（例如卸载时请求被去重窗口拦下、只写了日志）：这时绝不能用请求发出时的旧快照盖回去，
  // 否则最后一次输入会静默丢失。日志时间戳晚于请求发出时刻 = 内容不可能是这份快照。
  const cur = readPending()
  const expectedId = n.draft ? '' : n.id
  if (cur && cur.id === expectedId && cur.savedAt > snapshot.startedAt) return
  writePending({
    id: expectedId,
    draft: !!n.draft,
    dir: n.dir || state.prefs.dir || ROOT_DIR,
    content: snapshot.content,
    title: snapshot.title,
    tags: [...snapshot.tags],
    savedAt: Date.now(),
  })
}

async function doCommit(keepalive = false): Promise<boolean> {
  const n = state.note
  if (!n) return true
  // 注意：不要在这里把编辑器值写回 n.content —— 一旦请求失败，hasPendingEdit() 会变成 false，
  // 后面的自动保存 / 离开页面都会跳过。用局部变量取当前值，成功后再更新基线。
  const content = editorApi ? editorApi.getValue() : n.content
  const snapshot: CommitSnapshot = { content, title: n.title || '', tags: [...(n.tags || [])], startedAt: 0 }
  const empty = !content.trim()

  if (n.draft) {
    if (empty) {
      state.dirty = false
      state.saveState = 'empty'
      state.saveText = '空笔记 · 不会保存'
      return true
    }
    state.saveState = 'saving'
    const targetDir = n.dir || state.prefs.dir || ROOT_DIR
    try {
      snapshot.startedAt = Date.now()
      const created = await api.createNote(targetDir, content, snapshot.tags, snapshot.title.trim(), keepalive)
      const isCurrent = state.note === n
      // 请求在途期间用户可能又改了正文 / 标题 / 标签：保留当前值并标脏，别把它们冲掉
      const curContent = isCurrent && editorApi ? editorApi.getValue() : content
      const curTitle = isCurrent ? n.title || '' : snapshot.title
      const curTags = isCurrent ? [...(n.tags || [])] : snapshot.tags
      const changed =
        curContent !== snapshot.content || curTitle !== snapshot.title || !sameTags(curTags, snapshot.tags)
      // 草稿已经落盘：残留的草稿日志一律作废（可能是更早一次失败留下的旧内容）
      clearPendingForDraft()
      if (!isCurrent) {
        // 草稿在保存期间已被丢弃 / 切走（例如删草稿）：服务端已建好，只刷新列表
        await refreshTree().catch(() => {})
        return true
      }
      state.note = changed
        ? { ...created, draft: false, content: curContent, title: curTitle, tags: curTags }
        : { ...created, draft: false, content: snapshot.content, title: created.title || '' }
      state.selected = created.id
      state.prefs.selected = created.id
      state.prefs.dir = created.dir || targetDir
      if (changed) {
        state.dirty = true
        state.saveState = 'dirty'
        state.saveText = '未保存 ' + hhmm(new Date())
      } else {
        setSaved(new Date(created.updated))
      }
      persistPrefs()
      await refreshTree().catch(() => {})
      return true
    } catch (e: any) {
      failCommit(n, snapshot, e)
      return false
    }
  }

  const prevMeta = [...state.rootNotes, ...flattenNotes(state.roots)].find((m) => m.id === n.id)
  const prevTitle = prevMeta ? prevMeta.title : null
  state.saveState = 'saving'
  try {
    snapshot.startedAt = Date.now()
    const updated = await api.updateNote(n.id, snapshot.content, snapshot.tags, snapshot.title, keepalive)
    const isCurrent = state.note === n
    // 保存期间又输入了？那这份快照已经不是最新内容：只更新时间戳，保留当前值并保持 dirty
    const curContent = isCurrent && editorApi ? editorApi.getValue() : snapshot.content
    const curTitle = isCurrent ? n.title || '' : snapshot.title
    const curTags = isCurrent ? [...(n.tags || [])] : snapshot.tags
    const changed =
      curContent !== snapshot.content || curTitle !== snapshot.title || !sameTags(curTags, snapshot.tags)
    n.updated = updated.updated
    n.created = updated.created
    if (changed) {
      if (isCurrent) {
        state.dirty = true
        state.saveState = 'dirty'
        state.saveText = '未保存 ' + hhmm(new Date())
      }
    } else {
      n.content = snapshot.content
      n.title = updated.title || ''
      n.tags = updated.tags
      if (isCurrent) setSaved(new Date(updated.updated))
    }
    clearPendingIf(n.id, snapshot.content, snapshot.title, snapshot.tags)
    await refreshTree().catch(() => {})
    // 标题改名后给树里的对应行一个落位高亮过渡，避免文字生硬跳变
    if (prevTitle !== null && prevTitle !== (updated.title || '')) markMoved('n:' + n.id)
    return true
  } catch (e: any) {
    failCommit(n, snapshot, e)
    return false
  }
}

export async function saveNow() {
  const n = state.note
  if (!n) return
  const current = editorApi ? editorApi.getValue() : n.content
  const wasEmptyDraft = !!n.draft && !current.trim()
  const ok = await commit()
  // 保存失败时不要报「已保存」——否则会顶掉 doCommit 的失败提示，用户误以为已落盘
  if (!ok) return
  toast(wasEmptyDraft ? '空笔记不会保存' : '已保存 ' + hhmm(new Date()))
}

/** 离开页面 / 切后台时尽快落盘（keepalive 让浏览器别把请求掐掉；大的正文在 api 层会退回普通请求） */
export function flushOnLeave(keepalive: boolean) {
  const n = state.note
  if (!n) return
  if (!state.dirty && !hasPendingEdit()) return
  const content = editorApi ? editorApi.getValue() : n.content
  // 先把待存内容同步写进 localStorage：页面马上就没了，这是最后一道保险。
  // 日志每次都可以写（同步、幂等），不受下面的去重窗口限制。
  if (!(n.draft && !content.trim())) {
    writePending({
      id: n.draft ? '' : n.id,
      draft: !!n.draft,
      dir: n.dir || state.prefs.dir || ROOT_DIR,
      content,
      title: n.title || '',
      tags: [...(n.tags || [])],
      savedAt: Date.now(),
    })
  }
  // 同一次离开会连着触发 beforeunload + pagehide（+ visibilitychange），只发一次请求：
  // 草稿是 POST，重复发就会在服务端多建一篇笔记。
  const now = Date.now()
  if (now - lastLeaveFlushAt < LEAVE_FLUSH_WINDOW_MS) return
  lastLeaveFlushAt = now
  void commit(keepalive)
}

/** 打印当前笔记：把当前编辑器内容渲染成只读版式交给打印 */
export async function printNote() {
  const n = state.note
  if (!n) return
  const content = editorApi ? editorApi.getValue() : n.content
  state.printHTML = renderDoc(content)
  await nextTick()
  window.print()
}

/* ---------------- 导出（Markdown / PDF） ---------------- */

/** 当前最新正文：编辑器优先（源码模式就是纯文本区内容），没绑定时回退 state.note.content */
function latestContent(n: Note): string {
  return editorApi ? editorApi.getValue() : n.content
}

/** 当前笔记的原始有效标题：独立标题优先，空标题回退正文首行前 30 字符 */
export function currentTitle(): string {
  const n = state.note
  if (!n) return ''
  const content = latestContent(n)
  const t = (n.title || '').trim()
  if (t) return t
  return content.trim() ? deriveTitle(content) : ''
}

/**
 * 当前笔记标题（导出文件名 / 打印默认文件名用）。
 * 优先用笔记独立标题，空标题回退正文首行前 30 字符，再由 safeFileName 去掉非法文件名字符。
 */
export function exportTitle(): string {
  const n = state.note
  if (!n) return ''
  return safeFileName(effectiveTitle(n.title, latestContent(n)))
}

/**
 * 触发浏览器下载一个 Blob：隐藏的 <a download> + 稍后释放 object URL。
 * 下载是异步启动的，URL 不能立刻回收，否则下载可能拿不到数据。
 */
function downloadBlob(filename: string, blob: Blob) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.style.display = 'none'
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  setTimeout(() => URL.revokeObjectURL(url), 2000)
}

/** 读出 Blob 为 data: URL（导出 Markdown 时内嵌图片用） */
function blobToDataURL(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const fr = new FileReader()
    fr.onload = () => resolve(String(fr.result || ''))
    fr.onerror = () => reject(fr.error || new Error('读取图片失败'))
    fr.readAsDataURL(blob)
  })
}

function attachmentMime(path: string, blobType: string): string {
  if (blobType && blobType !== 'application/octet-stream') return blobType
  const ext = (path.split(/[?#]/)[0].split('.').pop() || '').toLowerCase()
  switch (ext) {
    case 'png':
      return 'image/png'
    case 'jpg':
    case 'jpeg':
      return 'image/jpeg'
    case 'gif':
      return 'image/gif'
    case 'webp':
      return 'image/webp'
    case 'svg':
      return 'image/svg+xml'
    default:
      return 'image/png'
  }
}

/**
 * 把 Markdown 里引用本机附件 /attachments/... 的图片替换成 data: URI：
 * 导出的 .md 单文件即可带图显示（离线 / 换设备都不丢图）。取图失败的保留原路径。
 */
async function embedMarkdownImages(
  md: string
): Promise<{ text: string; total: number; failed: number }> {
  const reMD = /!\[[^\]]*\]\((?:<)?(\/attachments\/[^)\s>]+)(?:>)?(?:\s+"[^"]*")?\)/g
  const reHTML = /(<img\b[^>]*?\bsrc=["'])(\/attachments\/[^"']+)(["'])/gi
  const paths = new Set<string>()
  let m: RegExpExecArray | null
  while ((m = reMD.exec(md))) paths.add(m[1])
  while ((m = reHTML.exec(md))) paths.add(m[2])
  if (!paths.size) return { text: md, total: 0, failed: 0 }

  const cache = new Map<string, string | null>()
  await Promise.all(
    Array.from(paths).map(async (p) => {
      try {
        const res = await fetch(p)
        if (!res.ok) throw new Error('HTTP ' + res.status)
        const blob = await res.blob()
        const typed = new Blob([blob], { type: attachmentMime(p, blob.type) })
        cache.set(p, await blobToDataURL(typed))
      } catch {
        cache.set(p, null)
      }
    })
  )

  let failed = 0
  let text = md.replace(reMD, (whole, p: string) => {
    const v = cache.get(p)
    if (!v) {
      failed++
      return whole
    }
    return whole.replace(p, v)
  })
  text = text.replace(reHTML, (whole, pre: string, p: string, post: string) => {
    const v = cache.get(p)
    if (!v) {
      failed++
      return whole
    }
    return pre + v + post
  })
  return { text, total: paths.size, failed }
}

/**
 * 导出当前笔记为 Markdown 文件：下载最新的 Markdown 正文（不含 front matter），
 * 引用到的本地附件图片转成 data: URI 内嵌（导出的单文件自带图片）。
 * 不改动 dirty / 保存状态，也不会触发保存。
 * @returns 实际下载的文件名；没有打开笔记或下载失败时返回 null
 */
export async function exportNoteMarkdown(): Promise<string | null> {
  const n = state.note
  if (!n) return null
  const content = latestContent(n)
  const filename = safeFileName(effectiveTitle(n.title, content)) + '.md'
  try {
    const { text, total, failed } = await embedMarkdownImages(content)
    downloadBlob(filename, new Blob([text], { type: 'text/markdown;charset=utf-8' }))
    if (total === 0) toast('已导出 ' + filename)
    else if (failed > 0) toast(`已导出 ${filename}（${total - failed}/${total} 张图片已内嵌）`)
    else toast(`已导出 ${filename}（已内嵌 ${total} 张图片）`)
    return filename
  } catch (e: any) {
    toast('导出失败：' + (e?.message || e))
    return null
  }
}

/**
 * 导出当前笔记为 PDF：由后台把 Markdown 排版成 PDF，前端拿到二进制后直接下载 .pdf 文件。
 * 与打印按钮（printNote → window.print）互不影响，不会动 document.title / state.printHTML。
 * @returns 实际下载的文件名；没有打开笔记、空笔记或导出失败时返回 null
 */
export async function exportNotePdf(): Promise<string | null> {
  const n = state.note
  if (!n) return null
  const content = latestContent(n)
  if (!content.trim()) {
    toast('空笔记无法导出 PDF')
    return null
  }
  const rawTitle = effectiveTitle(n.title, content)
  const filename = safeFileName(rawTitle) + '.pdf'
  try {
    const blob = await api.exportPdf(content, rawTitle)
    downloadBlob(filename, blob)
    toast('已导出 ' + filename)
    return filename
  } catch (e: any) {
    toast('导出失败：' + (e?.message || e))
    return null
  }
}

/** 切换源码模式：进入前先把最新编辑落盘，源码文本由 Editor 从 state.note.content 初始化 */
export async function toggleSource() {
  if (!state.note) return
  if (!state.sourceMode) {
    const ok = await commit()
    // 没落盘就进源码模式：源码视图拿到的是旧基线，退出时会把新输入覆盖掉
    if (!ok) return
    // 保存期间可能又有输入：把编辑器当前值同步成基线，源码视图与 IR 才看的是同一份内容
    if (editorApi) state.note.content = editorApi.getValue()
    state.sourceMode = true
  } else {
    state.sourceMode = false
    nextTickFocus()
  }
}

export async function newDraft(dir?: string, initial?: string) {
  if (state.dirty || hasPendingEdit()) {
    const ok = await commit()
    if (!ok) return
  }
  const target = dir || state.prefs.dir || ROOT_DIR
  const now = new Date().toISOString()
  const text = initial || ''
  state.note = { id: '', draft: true, title: '', content: text, tags: [], created: now, updated: now, dir: target }
  state.selected = null
  state.prefs.selected = null
  state.prefs.dir = target
  state.view = 'editor'
  state.sourceMode = false
  state.newDirParent = null
  state.renamingDir = null
  expandPath(target)
  if (text.trim()) {
    state.dirty = true
    state.saveState = 'dirty'
    state.saveText = '未保存 ' + hhmm(new Date())
  } else {
    state.dirty = false
    state.saveState = 'empty'
    state.saveText = '空笔记 · 不会保存'
  }
  state.docVersion++
  state.railOpen = false
  persistPrefs()
  nextTickFocus()
}

export async function deleteCurrent() {
  const n = state.note
  if (!n) return
  if (n.draft) {
    state.note = null
    state.selected = null
    state.prefs.selected = null
    state.dirty = false
    state.sourceMode = false
    // 用户明确丢掉了这份草稿：别让下次启动的兜底日志把它"救"回来。
    // 只清草稿类日志，避免误清掉另一篇笔记的兜底日志。
    const pendingNow = readPending()
    if (pendingNow?.draft) clearPending()
    persistPrefs()
    return
  }
  await deleteNoteById(n.id)
}

function findTreeNode(roots: TreeNode[], path: string): TreeNode | null {
  for (const n of roots) {
    if (n.path === path) return n
    const hit = findTreeNode(n.dirs, path)
    if (hit) return hit
  }
  return null
}

function flattenNotes(roots: TreeNode[]): NoteMeta[] {
  const out: NoteMeta[] = []
  const walk = (list: TreeNode[]) => {
    list.forEach((d) => {
      out.push(...d.notes)
      walk(d.dirs)
    })
  }
  walk(roots)
  return out
}

/** 删除后要「就近」打开的笔记：同目录下一再上一篇；同目录没有其它笔记则按目录树顺序取相邻一篇 */
export function neighborNoteAfterDelete(id: string, dir: string): string | null {
  const d = dir || ROOT_DIR
  // 根级笔记不是任何树节点（root 行不渲染），单独在 rootNotes 里找邻居
  const siblings: NoteMeta[] | null =
    d === ROOT_DIR ? state.rootNotes : findTreeNode(state.roots, d)?.notes || null
  if (siblings) {
    const i = siblings.findIndex((n) => n.id === id)
    if (i >= 0) {
      if (siblings[i + 1]) return siblings[i + 1].id
      if (i > 0) return siblings[i - 1].id
    }
  }
  // 兜底：按「根级笔记 + 整棵树」的展示顺序取相邻一篇
  const flat = [...state.rootNotes, ...flattenNotes(state.roots)]
  const idx = flat.findIndex((n) => n.id === id)
  if (idx >= 0) {
    if (flat[idx + 1]) return flat[idx + 1].id
    if (idx > 0) return flat[idx - 1].id
  }
  return null
}

/** 从左侧列表删除任意一篇笔记（直接进回收站，不弹确认框） */
export async function deleteNoteById(id: string) {
  const cur = state.note
  const isCurrent = !!cur && !cur.draft && cur.id === id
  // 删的是当前笔记：先把未保存的编辑落盘，否则回收站里只有上次保存的旧版本（撤销也找不回）
  if (isCurrent && (state.dirty || hasPendingEdit())) {
    const ok = await commit()
    if (!ok) return
  }
  // 删除当前打开的笔记前先记下邻居：删除完成后自动打开它，避免编辑区空着
  const nextId = isCurrent ? neighborNoteAfterDelete(id, state.note?.dir || state.prefs.dir || ROOT_DIR) : null
  // 先播放删除过渡（树行收起 / 当前笔记淡出），再发请求；失败时在 catch 里还原
  state.leavingKeys['n:' + id] = true
  if (isCurrent) state.editorLeaving = true
  await sleep(LEAVE_MS)
  try {
    await api.deleteNote(id)
    delete state.leavingKeys['n:' + id]
    if (isCurrent) {
      state.note = null
      state.selected = null
      state.prefs.selected = null
      state.sourceMode = false
      state.dirty = false
      state.saveState = 'saved'
      state.saveText = '已保存'
      state.editorLeaving = false
      persistPrefs()
    }
    await Promise.all([refreshTree().catch(() => {}), refreshTrash().catch(() => {})])
    if (isCurrent && nextId) {
      try {
        await openNote(nextId, true)
      } catch {
        /* 打开邻居失败就停在空状态 */
      }
    }
    toast('已移入回收站 · 30 天后自动清理', '撤销', () => {
      void restoreTrash(id)
    })
  } catch (e: any) {
    delete state.leavingKeys['n:' + id]
    state.editorLeaving = false
    toast('删除失败：' + (e?.message || e))
  }
}

/* ---------------- 笔记右键菜单：复制 / 删除 ---------------- */

export function openNoteCtx(e: MouseEvent, n: NoteMeta, dir: string) {
  e.preventDefault()
  e.stopPropagation()
  state.ctxMenu = {
    show: true,
    x: e.clientX,
    y: e.clientY,
    kind: 'note',
    id: n.id,
    dir,
    title: n.title || '无标题',
    path: '',
    isRoot: false,
  }
}

/** 目录行右键菜单：新建子目录 / 重命名 / 删除（根目录后两项禁用） */
export function openDirCtx(e: MouseEvent, node: TreeNode, root: boolean) {
  e.preventDefault()
  e.stopPropagation()
  state.ctxMenu = {
    show: true,
    x: e.clientX,
    y: e.clientY,
    kind: 'dir',
    id: '',
    dir: '',
    title: node.name,
    path: node.path,
    isRoot: root,
  }
}

export function closeNoteCtx() {
  state.ctxMenu.show = false
  state.edMenu.show = false
}

/* ---------------- 导入笔记弹窗 ---------------- */

/**
 * 打开导入弹窗：导入目标在弹窗里选择（默认根目录）。
 * 互斥：同一时间只支持一个后台导入任务（含飞入途中），占用期间任何入口都不得开启新导入。
 */
export function openImport() {
  closeNoteCtx()
  state.settingsOpen = false
  state.paletteOpen = false
  if (isBgBusy()) {
    toast('已有后台导入任务在进行中，同一时间只支持一个')
    showAttn()
    return
  }
  state.importOpen = true
}

/** 设置里「手动清理未引用图片」：清掉没有被任何笔记（含回收站）引用的附件，释放磁盘空间 */
export async function cleanupAttachments() {
  if (state.cleaningAttachments) return
  state.cleaningAttachments = true
  try {
    const res = await api.cleanupAttachments()
    if (res.removed > 0) toast(`已清理 ${res.removed} 张未引用图片，释放 ${formatBytes(res.freed)}`)
    else toast('没有需要清理的未引用图片')
  } catch (e: any) {
    toast('清理失败：' + (e?.message || e))
  } finally {
    state.cleaningAttachments = false
  }
}

function formatBytes(n: number): string {
  if (n < 1024) return n + ' B'
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB'
  return (n / 1024 / 1024).toFixed(1) + ' MB'
}

export function closeImport() {
  state.importOpen = false
}

/**
 * 清空当前打开的笔记，回到空态。
 * 导入撤销会把当前笔记一起移入回收站，这时要让编辑区回到空态，而不是继续显示已删的笔记。
 */
export function clearCurrentNote() {
  if (!state.note) return
  state.note = null
  state.selected = null
  state.prefs.selected = null
  state.sourceMode = false
  state.dirty = false
  state.saveState = 'empty'
  state.saveText = '空笔记 · 不会保存'
  persistPrefs()
}

/** 目录就地重命名：展开目标目录的父级（保证输入行可见）并打开输入框（root 受保护，不允许改） */
export function startRenameDir(path: string) {
  if (!path || path === ROOT_DIR) return
  cancelNewDir()
  const parent = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : ''
  if (parent) {
    expandPath(parent)
    state.prefs.collapsed[parent] = false
    persistPrefs()
  }
  state.renamingDir = path
}

export function cancelRenameDir() {
  state.renamingDir = null
}

/** 在标题（正文第一个非空行）末尾追加“ - 复制”后缀，保留该行原有 Markdown 前缀 */
export function copyTitleContent(content: string): string {
  const lines = String(content || '').replace(/\r\n/g, '\n').split('\n')
  for (let i = 0; i < lines.length; i++) {
    if (lines[i].trim() !== '') {
      lines[i] = lines[i].replace(/\s+$/, '') + ' - 复制'
      break
    }
  }
  return lines.join('\n')
}

/** 复制笔记：在当前目录创建一篇标题带“ - 复制”后缀的同内容笔记 */
export async function duplicateNote(id: string, fallbackDir = ROOT_DIR) {
  try {
    if (state.note && state.note.id === id && (state.dirty || hasPendingEdit())) {
      const ok = await commit()
      if (!ok) return
    }
    const src = await api.getNote(id)
    const dir = src.dir || fallbackDir || ROOT_DIR
    const content = copyTitleContent(src.content)
    const dupTitle = src.title ? src.title + ' - 复制' : ''
    await api.createNote(dir, content, src.tags || [], dupTitle)
    expandPath(dir)
    await refreshTree()
    toast('已复制笔记到 ' + displayDir(dir))
  } catch (e: any) {
    toast('复制失败：' + (e?.message || e))
  }
}

/* ---------------- trash ---------------- */

export async function showTrash() {
  if (state.dirty || hasPendingEdit()) {
    const ok = await commit()
    if (!ok) return
  }
  state.note = null
  state.view = 'trash'
  state.selected = null
  state.prefs.selected = null
  state.sourceMode = false
  state.newDirParent = null
  state.renamingDir = null
  state.railOpen = false
  persistPrefs()
  await refreshTrash()
}

export function backFromTrash() {
  state.view = 'editor'
  state.selected = null
  state.sourceMode = false
  state.newDirParent = null
}

export async function restoreTrash(id: string) {
  try {
    const n = await api.restore(id)
    await Promise.all([refreshTree(), refreshTrash()])
    toast('已恢复到 ' + displayDir(n.dir || ROOT_DIR))
  } catch (e: any) {
    toast('恢复失败：' + (e?.message || e))
  }
}

export function destroyTrash(item: TrashItem) {
  askConfirm(`「${item.title}」将从磁盘彻底删除，无法恢复。`, '彻底删除', async () => {
    try {
      await api.destroyTrash(item.id)
      await refreshTrash()
      toast('已彻底删除')
    } catch (e: any) {
      toast('删除失败：' + (e?.message || e))
    }
  })
}

/* ---------------- dirs / move ---------------- */

/**
 * 新建目录。
 * @param input 目录名，可用 `/` 分层；以 `root` 开头时按绝对路径（root/...）处理
 * @param parent 基准父目录（省略时用 prefs.dir，保持命令面板「新建目录…」的旧行为）
 * @returns 创建后的完整路径；失败或输入为空返回 null
 */
export async function createDir(input: string, parent?: string): Promise<string | null> {
  const raw = input.trim().replace(/^\/+|\/+$/g, '')
  if (!raw) return null
  const parts = raw.split('/').map((x) => x.trim()).filter(Boolean)
  if (!parts.length) return null
  let full: string
  if (parts[0] === ROOT_DIR) {
    // 唯一的绝对路径特例：用户直接写了 root/... 全路径
    full = parts.join('/')
  } else {
    const rawBase = ((parent ?? state.prefs.dir) || ROOT_DIR).replace(/^\/+|\/+$/g, '')
    // 基准目录非法（既不是 root 也不是 root/...）时回落到根目录
    const base = rawBase === ROOT_DIR || rawBase.startsWith(ROOT_DIR + '/') ? rawBase : ROOT_DIR
    full = base + '/' + parts.join('/')
  }
  try {
    const res = await api.createDir(full)
    state.prefs.dir = res.path
    expandPath(res.path)
    persistPrefs()
    await refreshTree()
    toast('已创建 ' + displayDir(res.path))
    return res.path
  } catch (e: any) {
    toast('创建目录失败：' + (e?.message || e))
    return null
  }
}

export async function moveCurrentTo(dir: string) {
  const n = state.note
  if (!n) return
  if (n.draft) {
    state.prefs.dir = dir
    n.dir = dir
    expandPath(dir)
    persistPrefs()
    toast('已移到 ' + displayDir(dir))
    return
  }
  try {
    // 不要提前把编辑器值写回 n.content：那会让 hasPendingEdit() 变 false，防抖窗口内的输入就被跳过
    if (state.dirty || hasPendingEdit()) {
      const ok = await commit()
      if (!ok) return
    }
    const moved = await api.moveNote(n.id, dir, 0)
    state.note = { ...moved, draft: false }
    state.selected = moved.id
    state.prefs.selected = moved.id
    state.prefs.dir = moved.dir || dir
    expandPath(moved.dir || dir)
    persistPrefs()
    await refreshTree().catch(() => {})
    toast('已移到 ' + displayDir(moved.dir || dir))
  } catch (e: any) {
    toast('移动失败：' + (e?.message || e))
  }
}

/* ---------------- 目录树拖拽排序 ---------------- */

/** 过滤状态下目录树只是子集，顺序没有意义：此时禁用拖动 */
export function canReorder(): boolean {
  return !state.railSearch.trim()
}

function mapDirPrefix(p: string, from: string, to: string): string {
  if (p === from) return to
  if (p.startsWith(from + '/')) return to + p.slice(from.length)
  return p
}

/** 拖动笔记到目标目录的指定位置（index 为移除自身后的下标，由调用方算好） */
export async function moveNoteTo(id: string, dir: string, index: number) {
  try {
    if (state.dirty || hasPendingEdit()) {
      const ok = await commit()
      if (!ok) return
    }
    // 乐观落位：立刻把笔记挪到目标位置并播放落位动画，不等网络往返（失败时 refreshTree 还原）
    const det = takeNoteLocal(id)
    if (det) {
      if (insertNoteLocal(dir, det.note, index)) {
        recountTree()
        markMoved('n:' + id)
      } else {
        insertNoteLocal(det.dir, det.note, det.index)
      }
    }
    const moved = await api.moveNote(id, dir, index)
    if (state.note && state.note.id === id) {
      state.note.dir = moved.dir
      if (state.selected === id) state.prefs.dir = moved.dir
      persistPrefs()
    }
    expandPath(dir)
    await refreshTree().catch(() => {})
  } catch (e: any) {
    toast('移动失败：' + (e?.message || e))
    await refreshTree().catch(() => {})
  }
}

/** 拖动目录到目标父目录的指定位置（同父即重排；index 为移除自身后的下标） */
export async function moveDirTo(path: string, parent: string, index: number) {
  try {
    // 目录拖动前先把当前编辑内容落盘，避免之后刷新树时状态错位
    if (state.dirty || hasPendingEdit()) {
      const ok = await commit()
      if (!ok) return
    }
    // 乐观落位：立即挪动目录节点（跨父级时同步重写子树路径与选中/折叠状态）
    let optimisticPath = path
    const det = takeDirLocal(path)
    if (det) {
      const oldPath = det.oldPath
      const name = det.node.name
      optimisticPath = det.parent === parent ? oldPath : (parent === ROOT_DIR ? ROOT_DIR + '/' + name : parent + '/' + name)
      if (insertDirLocal(parent, det.node, index)) {
        rewriteDirPaths(det.node, oldPath, optimisticPath)
        remapDirState(oldPath, optimisticPath)
        markMoved('d:' + optimisticPath)
      } else {
        insertDirLocal(det.parent, det.node, det.index)
        optimisticPath = oldPath
      }
    }
    const res = await api.moveDir(path, parent, index)
    const np = res.path || optimisticPath
    if (np !== optimisticPath) {
      remapDirState(optimisticPath, np)
      optimisticPath = np
    }
    expandPath(parent)
    await refreshTree().catch(() => {})
  } catch (e: any) {
    toast('移动目录失败：' + (e?.message || e))
    await refreshTree().catch(() => {})
  }
}

/** 重命名目录：同父目录内改名；成功后同步选中目录 / 笔记归属 / 折叠状态 */
export async function renameDir(path: string, toRaw: string): Promise<string | null> {
  const to = toRaw.trim()
  if (!to || to === path) return null
  const parent = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : ''
  const nextPath = parent ? parent + '/' + to : to
  try {
    if (state.dirty || hasPendingEdit()) {
      const ok = await commit()
      if (!ok) return null
    }
    const res = await api.renameDir(path, nextPath)
    const np = res.path || nextPath
    if (np !== path) {
      state.prefs.dir = mapDirPrefix(state.prefs.dir, path, np)
      if (state.note && state.note.dir) state.note.dir = mapDirPrefix(state.note.dir, path, np)
      const next: Record<string, boolean> = {}
      Object.keys(state.prefs.collapsed).forEach((k) => {
        next[mapDirPrefix(k, path, np)] = state.prefs.collapsed[k]
      })
      state.prefs.collapsed = next
      if (state.newDirParent) state.newDirParent = mapDirPrefix(state.newDirParent, path, np)
      expandPath(np)
      persistPrefs()
    }
    if (state.renamingDir) state.renamingDir = null
    await refreshTree()
    toast('已重命名为「' + displayDir(np) + '」')
    return np
  } catch (e: any) {
    toast('重命名失败：' + (e?.message || e))
    return null
  }
}

/** 统计目录节点整棵子树里的笔记数与子目录数（不含自身） */
function countDirTree(node: TreeNode): { notes: number; dirs: number } {
  let notes = node.notes.length
  let dirs = node.dirs.length
  for (const d of node.dirs) {
    const c = countDirTree(d)
    notes += c.notes
    dirs += c.dirs
  }
  return { notes, dirs }
}

/** 删除目录（含整棵子树）：里面的笔记移入回收站（30 天后自动清理），子目录一并删除；二次确认后执行 */
export async function requestDeleteDir(path: string) {
  if (path === ROOT_DIR) {
    toast('根目录不能删除')
    return
  }
  const node = findTreeNode(state.roots, path)
  if (!node) return
  const parent = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : ''
  const inDeleted = (dir: string) => dir === path || dir.startsWith(path + '/')
  const { notes, dirs } = countDirTree(node)
  const desc: string[] = []
  if (notes > 0) desc.push(`${notes} 篇笔记将移入回收站（30 天后自动清理）`)
  if (dirs > 0) desc.push(`${dirs} 个子目录将一并删除`)
  const msg = desc.length
    ? `确定删除目录「${node.name}」？其中${desc.join('，')}。`
    : `确定删除目录「${node.name}」？删除后不可恢复。`

  const cur = state.note
  const curInDeleted = !!cur && !cur.draft && inDeleted(cur.dir || '')
  const selInDeleted = !!state.selected && flattenNotes(state.roots).some((n) => n.id === state.selected && inDeleted(n.dir || ''))
  // 删除的是当前打开的笔记：先记下删除后要打开的替代笔记（优先父目录 / 根级，其次其它目录）
  let nextId: string | null = null
  if (curInDeleted) {
    const rest = flattenNotes(state.roots).filter((n) => !inDeleted(n.dir || ''))
    const prefDir = parent || ROOT_DIR
    const rootLevel = state.rootNotes.filter((n) => !inDeleted(n.dir || ''))
    const candidates = prefDir === ROOT_DIR ? [...rootLevel, ...rest] : [...rest, ...rootLevel]
    nextId = (candidates.find((n) => (n.dir || ROOT_DIR) === prefDir) || candidates[0] || null)?.id || null
  }

  askConfirm(msg, '删除目录', async () => {
    // 先播放目录行删除过渡，再真正删除
    state.leavingKeys['d:' + path] = true
    await sleep(LEAVE_MS)
    try {
      if (state.dirty || hasPendingEdit()) {
        const ok = await commit()
        if (!ok) {
          delete state.leavingKeys['d:' + path]
          return
        }
      }
      const res = await api.deleteDir(path)
      delete state.leavingKeys['d:' + path]
      if (state.prefs.dir === path || state.prefs.dir.startsWith(path + '/')) {
        state.prefs.dir = parent || ROOT_DIR
      }
      if (curInDeleted) {
        state.note = null
        state.sourceMode = false
        state.dirty = false
        state.saveState = 'saved'
        state.saveText = '已保存'
      }
      if (curInDeleted || selInDeleted) {
        state.selected = null
        state.prefs.selected = null
      }
      const next: Record<string, boolean> = {}
      Object.keys(state.prefs.collapsed).forEach((k) => {
        if (k === path || k.startsWith(path + '/')) return
        next[k] = state.prefs.collapsed[k]
      })
      state.prefs.collapsed = next
      if (state.newDirParent === path || (state.newDirParent || '').startsWith(path + '/')) state.newDirParent = null
      if (state.renamingDir === path) state.renamingDir = null
      if (parent) expandPath(parent)
      persistPrefs()
      await Promise.all([refreshTree().catch(() => {}), refreshTrash().catch(() => {})])
      if (curInDeleted && nextId) {
        try {
          await openNote(nextId, true)
        } catch {
          /* 打开替代笔记失败就停在空状态 */
        }
      }
      const n = typeof res?.trashed === 'number' ? res.trashed : notes
      toast(n > 0 ? `已删除目录「${node.name}」，${n} 篇笔记已移入回收站` : `已删除目录「${node.name}」`)
    } catch (e: any) {
      delete state.leavingKeys['d:' + path]
      toast('删除失败：' + (e?.message || e))
      await refreshTree().catch(() => {})
    }
  })
}

/* ---------------- tags on note ---------------- */

// 界面已不提供标签编辑（用户反馈作用不大）：磁盘笔记 front matter 里的 tags 字段仍然保留，
// 保存时 note.tags 原样回传（见 doCommit），旧笔记与导入的标签数据不会丢。
