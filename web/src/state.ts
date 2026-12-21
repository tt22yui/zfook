import { nextTick, reactive } from 'vue'
import { api } from './api'
import type { Note, NoteMeta, Prefs, TagCount, ThemePref, TrashItem, TreeNode } from './types'
import { deriveTitle, effectiveTitle, hhmm, safeFileName, titleOf } from './lib/utils'
import { renderDoc } from './lib/markdown'

export interface EditorApi {
  getValue(): string
  setValue(v: string): void
  focus(): void
  runAction(kind: string, arg?: { rows: number; cols: number }): void
  setTheme(theme: 'dark' | 'light'): void
}

const DEFAULT_PREFS: Prefs = {
  theme: 'dark',
  autosaveMin: 5,
  collapsed: {},
  selected: null,
  dir: 'inbox',
  tag: null,
}

export const state = reactive({
  ready: false,
  roots: [] as TreeNode[],
  tags: [] as TagCount[],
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
  railOpen: false,
  railSearch: '',
  docVersion: 0,
  toast: { show: false, msg: '', action: '', fn: null as null | (() => void) },
  confirm: { show: false, text: '', label: '删除', fn: null as null | (() => void) },
  settingsOpen: false,
  aboutOpen: false,
  paletteOpen: false,
  dirPopOpen: false,
  dirInputNonce: 0,
  printHTML: '',
  ctxMenu: { show: false, x: 0, y: 0, kind: 'note' as 'note' | 'dir', id: '', dir: '', title: '', path: '', isRoot: false },
  version: '0.1.9',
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

  await Promise.all([refreshTree(), refreshTags(), refreshTrash()])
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

/* ---------------- data refresh ---------------- */

export async function refreshTree() {
  const seq = ++treeSeq
  const roots = await api.tree(state.prefs.tag || '', state.railSearch.trim())
  if (seq !== treeSeq) return
  state.roots = roots
}

export async function refreshTags() {
  state.tags = await api.tags()
}

export async function refreshTrash() {
  state.trash = await api.trash()
}

/* ---------------- tree helpers ---------------- */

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

export function toggleDir(path: string) {
  state.prefs.collapsed[path] = !state.prefs.collapsed[path]
  persistPrefs()
}

export function selectDir(path: string) {
  state.prefs.dir = path
  state.prefs.collapsed[path] = !state.prefs.collapsed[path]
  if (state.view === 'trash') {
    state.view = 'editor'
    state.selected = null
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

export function toggleTag(tag: string) {
  selectTag(state.prefs.tag === tag ? null : tag)
}

export function selectTag(tag: string | null) {
  state.prefs.tag = tag
  persistPrefs()
  void refreshTree()
}

export function openDirInput() {
  if (state.view === 'trash') {
    state.view = 'editor'
    state.sourceMode = false
  }
  cancelNewDir()
  state.dirInputNonce++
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
  state.dirty = true
  state.saveState = 'dirty'
  state.saveText = '未保存 ' + hhmm(new Date())
}

/* ---------------- notes ---------------- */

export async function openNote(id: string, initial = false) {
  if (!initial) {
    if (state.dirty || hasPendingEdit()) await commit()
  }
  const n = await api.getNote(id)
  state.note = { ...n, title: n.title || '', draft: false }
  state.selected = id
  state.view = 'editor'
  state.sourceMode = false
  state.newDirParent = null
  state.renamingDir = null
  const dir = n.dir || 'inbox'
  state.prefs.dir = dir
  state.prefs.selected = id
  expandPath(dir)
  setSaved(n.updated)
  state.docVersion++
  persistPrefs()
  if (!initial) void nextTickFocus()
}

function nextTickFocus() {
  setTimeout(() => {
    if (!state.sourceMode) editorApi?.focus()
  }, 30)
}

let committing: Promise<void> | null = null

export async function commit(keepalive = false) {
  // 并发调用（例如失焦保存和切换笔记同时触发）串行化：等正在进行的保存结束，
  // 若已经落盘就不再重复写（草稿尤其不能重复创建）
  if (committing) {
    await committing
    if (!state.note) return
    if (!state.dirty && !hasPendingEdit() && !state.note.draft) return
  }
  const p = doCommit(keepalive)
  committing = p
  try {
    await p
  } finally {
    if (committing === p) committing = null
  }
}

async function doCommit(keepalive = false) {
  const n = state.note
  if (!n) return
  if (editorApi) n.content = editorApi.getValue()
  const content = n.content
  const empty = !content.trim()

  if (n.draft) {
    if (empty) {
      state.dirty = false
      state.saveState = 'empty'
      state.saveText = '空笔记 · 不会保存'
      return
    }
    state.saveState = 'saving'
    try {
      const targetDir = n.dir || state.prefs.dir || 'inbox'
      const created = await api.createNote(targetDir, content, n.tags || [], (n.title || '').trim(), keepalive)
      state.note = { ...created, draft: false, content, title: created.title || '' }
      state.selected = created.id
      state.prefs.selected = created.id
      state.prefs.dir = created.dir || targetDir
      setSaved(new Date(created.updated))
      persistPrefs()
      await Promise.all([refreshTree(), refreshTags()])
    } catch (e: any) {
      state.saveState = 'dirty'
      toast('保存失败：' + (e?.message || e))
    }
    return
  }

  state.saveState = 'saving'
  try {
    const updated = await api.updateNote(n.id, content, n.tags || [], n.title || '', keepalive)
    n.updated = updated.updated
    n.created = updated.created
    n.tags = updated.tags
    n.title = updated.title || ''
    setSaved(new Date(updated.updated))
    await Promise.all([refreshTree(), refreshTags()])
  } catch (e: any) {
    state.saveState = 'dirty'
    toast('保存失败：' + (e?.message || e))
  }
}

export async function saveNow() {
  const n = state.note
  if (!n) return
  const current = editorApi ? editorApi.getValue() : n.content
  const wasEmptyDraft = !!n.draft && !current.trim()
  await commit()
  toast(wasEmptyDraft ? '空笔记不会保存' : '已保存 ' + hhmm(new Date()))
}

/** 离开页面 / 切后台时尽快落盘（keepalive 让浏览器别把请求掐掉） */
export function flushOnLeave(keepalive: boolean) {
  if (!state.note) return
  if (state.dirty || hasPendingEdit()) void commit(keepalive)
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

/**
 * 导出当前笔记为 Markdown 文件：直接下载最新的 Markdown 正文（不含 front matter）。
 * 不改动 dirty / 保存状态，也不会触发保存。
 * @returns 实际下载的文件名；没有打开笔记或下载失败时返回 null
 */
export async function exportNoteMarkdown(): Promise<string | null> {
  const n = state.note
  if (!n) return null
  const content = latestContent(n)
  const filename = safeFileName(effectiveTitle(n.title, content)) + '.md'
  try {
    downloadBlob(filename, new Blob([content], { type: 'text/markdown;charset=utf-8' }))
    toast('已导出 ' + filename)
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
    await commit()
    state.sourceMode = true
  } else {
    state.sourceMode = false
    nextTickFocus()
  }
}

export async function newDraft(dir?: string, initial?: string) {
  if (state.dirty || hasPendingEdit()) await commit()
  const target = dir || state.prefs.dir || 'inbox'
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
  const node = findTreeNode(state.roots, dir)
  if (node) {
    const i = node.notes.findIndex((n) => n.id === id)
    if (i >= 0) {
      if (node.notes[i + 1]) return node.notes[i + 1].id
      if (i > 0) return node.notes[i - 1].id
    }
  }
  const flat = flattenNotes(state.roots)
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
  // 删除当前打开的笔记前先记下邻居：删除完成后自动打开它，避免编辑区空着
  const nextId = isCurrent ? neighborNoteAfterDelete(id, cur?.dir || state.prefs.dir || 'inbox') : null
  try {
    await api.deleteNote(id)
    if (isCurrent) {
      state.note = null
      state.selected = null
      state.prefs.selected = null
      state.sourceMode = false
      state.dirty = false
      setSaved(new Date())
      persistPrefs()
    }
    await Promise.all([refreshTree(), refreshTags(), refreshTrash()])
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
}

/** 目录就地重命名：展开目标目录的父级（保证输入行可见）并打开输入框 */
export function startRenameDir(path: string) {
  if (!path || path === 'inbox' || path === 'notes') return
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
export async function duplicateNote(id: string, fallbackDir = 'inbox') {
  try {
    if (state.note && state.note.id === id && (state.dirty || hasPendingEdit())) await commit()
    const src = await api.getNote(id)
    const dir = src.dir || fallbackDir || 'inbox'
    const content = copyTitleContent(src.content)
    const dupTitle = src.title ? src.title + ' - 复制' : ''
    await api.createNote(dir, content, src.tags || [], dupTitle)
    expandPath(dir)
    await Promise.all([refreshTree(), refreshTags()])
    toast('已复制笔记到 ' + dir)
  } catch (e: any) {
    toast('复制失败：' + (e?.message || e))
  }
}

/* ---------------- trash ---------------- */

export async function showTrash() {
  if (state.dirty || hasPendingEdit()) await commit()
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
    await Promise.all([refreshTree(), refreshTags(), refreshTrash()])
    toast('已恢复到 ' + (n.dir || 'inbox'))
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
 * @param input 目录名，可用 `/` 分层；以 `inbox` / `notes` 开头时按绝对路径处理
 * @param parent 基准父目录（省略时用 prefs.dir，保持命令面板 / DirPop「新建目录…」的旧行为）
 * @returns 创建后的完整路径；失败或输入为空返回 null
 */
export async function createDir(input: string, parent?: string): Promise<string | null> {
  const raw = input.trim().replace(/^\/+|\/+$/g, '')
  if (!raw) return null
  const parts = raw.split('/').map((x) => x.trim()).filter(Boolean)
  if (!parts.length) return null
  let full: string
  if (parts[0] === 'inbox' || parts[0] === 'notes') {
    full = parts.join('/')
  } else {
    const base = ((parent ?? state.prefs.dir) || 'inbox').replace(/^\/+|\/+$/g, '')
    full = base + '/' + parts.join('/')
  }
  try {
    const res = await api.createDir(full)
    state.prefs.dir = res.path
    expandPath(res.path)
    persistPrefs()
    await refreshTree()
    toast('已创建 ' + res.path)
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
    toast('已移到 ' + dir)
    return
  }
  try {
    if (editorApi) n.content = editorApi.getValue()
    if (state.dirty || hasPendingEdit()) {
      await commit()
    }
    const moved = await api.moveNote(n.id, dir, 0)
    state.note = { ...moved, draft: false }
    state.selected = moved.id
    state.prefs.selected = moved.id
    state.prefs.dir = moved.dir || dir
    expandPath(moved.dir || dir)
    persistPrefs()
    await refreshTree()
    toast('已移到 ' + (moved.dir || dir))
  } catch (e: any) {
    toast('移动失败：' + (e?.message || e))
  }
}

/* ---------------- 目录树拖拽排序 ---------------- */

/** 过滤状态下目录树只是子集，顺序没有意义：此时禁用拖动 */
export function canReorder(): boolean {
  return !state.prefs.tag && !state.railSearch.trim()
}

function mapDirPrefix(p: string, from: string, to: string): string {
  if (p === from) return to
  if (p.startsWith(from + '/')) return to + p.slice(from.length)
  return p
}

/** 拖动笔记到目标目录的指定位置（index 为移除自身后的下标，由调用方算好） */
export async function moveNoteTo(id: string, dir: string, index: number) {
  try {
    if (state.dirty || hasPendingEdit()) await commit()
    const moved = await api.moveNote(id, dir, index)
    if (state.note && state.note.id === id) {
      state.note.dir = moved.dir
      if (state.selected === id) state.prefs.dir = moved.dir
      persistPrefs()
    }
    expandPath(dir)
    await refreshTree()
  } catch (e: any) {
    toast('移动失败：' + (e?.message || e))
    await refreshTree().catch(() => {})
  }
}

/** 拖动目录到目标父目录的指定位置（同父即重排；index 为移除自身后的下标） */
export async function moveDirTo(path: string, parent: string, index: number) {
  try {
    // 目录拖动前先把当前编辑内容落盘，避免之后刷新树时状态错位
    if (state.dirty || hasPendingEdit()) await commit()
    const res = await api.moveDir(path, parent, index)
    const np = res.path || path
    if (np !== path) {
      state.prefs.dir = mapDirPrefix(state.prefs.dir, path, np)
      if (state.note && state.note.dir) state.note.dir = mapDirPrefix(state.note.dir, path, np)
      const next: Record<string, boolean> = {}
      Object.keys(state.prefs.collapsed).forEach((k) => {
        next[mapDirPrefix(k, path, np)] = state.prefs.collapsed[k]
      })
      state.prefs.collapsed = next
      expandPath(np)
      persistPrefs()
    }
    expandPath(parent)
    await refreshTree()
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
    if (state.dirty || hasPendingEdit()) await commit()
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
    toast('已重命名为「' + to + '」')
    return np
  } catch (e: any) {
    toast('重命名失败：' + (e?.message || e))
    return null
  }
}

/** 删除目录（仅空目录可删）：非空时只提示不动手；空目录二次确认后删除 */
export async function requestDeleteDir(path: string) {
  if (path === 'inbox' || path === 'notes') {
    toast('根目录不能删除')
    return
  }
  const node = findTreeNode(state.roots, path)
  if (!node) return
  if (node.notes.length > 0 || node.dirs.length > 0) {
    const parts: string[] = []
    if (node.notes.length > 0) parts.push(node.notes.length + ' 篇笔记')
    if (node.dirs.length > 0) parts.push(node.dirs.length + ' 个子目录')
    toast('目录非空（' + parts.join(' / ') + '），请先移走或删除其中的内容')
    return
  }
  askConfirm(`确定删除空目录「${node.name}」？此目录为空，删除后不可恢复。`, '删除目录', async () => {
    try {
      if (state.dirty || hasPendingEdit()) await commit()
      await api.deleteDir(path)
      const parent = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : ''
      if (state.prefs.dir === path || state.prefs.dir.startsWith(path + '/')) {
        state.prefs.dir = parent || 'inbox'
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
      await refreshTree()
      toast('已删除目录「' + node.name + '」')
    } catch (e: any) {
      toast('删除失败：' + (e?.message || e))
      await refreshTree().catch(() => {})
    }
  })
}

/* ---------------- tags on note ---------------- */

export function addTag(tag: string) {
  const n = state.note
  if (!n) return
  const v = tag.trim().replace(/^#/, '')
  if (!v) return
  if (!n.tags.includes(v)) n.tags = [...n.tags, v]
  state.dirty = true
  state.saveState = 'dirty'
  state.saveText = '未保存 ' + hhmm(new Date())
}

export function removeTag(tag: string) {
  const n = state.note
  if (!n) return
  n.tags = n.tags.filter((t) => t !== tag)
  state.dirty = true
  state.saveState = 'dirty'
  state.saveText = '未保存 ' + hhmm(new Date())
}
