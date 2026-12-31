<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, watchEffect } from 'vue'
import Vditor from 'vditor'
import {
  askConfirm,
  bindEditor,
  closeNoteCtx,
  commit,
  displayDir,
  hasPendingEdit,
  onEditorInput,
  refreshTree,
  resolvedTheme,
  ROOT_DIR,
  state,
  toast,
  toggleSource,
  onTitleInput as updateTitle,
  type EditorApi,
} from '../state'
import type { Note } from '../types'
import { api as http } from '../api'
import { isMobile } from '../lib/viewport'
import { fullTime, words } from '../lib/utils'
import {
  duplicateLine,
  handleListBackspace,
  handleListTab,
  insertImage,
  rememberEditorSelection,
  runAction,
  type MdAction,
  type TableSize,
} from './editor/commands'

const mountRef = ref<HTMLElement | null>(null)
const imgPickRef = ref<HTMLInputElement | null>(null)
const srcRef = ref<HTMLTextAreaElement | null>(null)

let vd: Vditor | null = null
let ready = false
let savedImgRange: Range | null = null

/**
 * 方案 A「静默锁定」（桌面 + 移动统一）：打开已有笔记时编辑区处于锁定态
 * （版式不变，但 contenteditable=false —— 不能输入、没有光标、不自动聚焦、不弹键盘）。
 * 点正文任意位置解锁并把光标定位到点击处；失焦 / Esc / 手机端「完成」后重新锁定。
 * 新建草稿（state.note.draft）不锁，直接聚焦可写。
 */
const locked = ref(true)

/** 当前是否处于锁定只读态：草稿（新建笔记）永不锁定 */
const isLocked = computed(() => locked.value && !!state.note && !state.note.draft)
// 同步给全局：顶栏保存按钮据此把「已保存」显示为「只读」
watchEffect(() => {
  state.editorLocked = isLocked.value
})

/** 空笔记占位：由组件自己渲染在 .ed 内（与首行文字同原点/同字体行高，避免占位与首行错位） */
const showPlaceholder = computed(() => {
  const n = state.note
  return !!n && !state.sourceMode && !(n.content || '').trim()
})

/** 切换笔记 / 新建草稿时的正文淡入（改 docVersion 触发） */
const docIn = ref(false)
let docInTimer = 0
function playDocIn() {
  docIn.value = false
  requestAnimationFrame(() => {
    docIn.value = true
    window.clearTimeout(docInTimer)
    docInTimer = window.setTimeout(() => {
      docIn.value = false
    }, 300)
  })
}

const showEditor = computed(() => state.view === 'editor' && !!state.note)
const currentDir = computed(() => {
  const n = state.note
  if (!n) return ''
  return displayDir(n.dir || state.prefs.dir || ROOT_DIR)
})
const metaCreated = computed(() => (state.note ? fullTime(state.note.created) : '—'))
const metaWords = computed(() => (state.note ? words(state.note.content) : 0))
/** 标题输入框宽度跟随标题长度（中文按 14px、西文按 8px 估算，夹在 110~560px） */
const titleWidth = computed(() => {
  const t = state.note?.title || ''
  let w = 26
  for (const ch of t) w += ch.charCodeAt(0) > 255 ? 14 : 8
  return Math.min(560, Math.max(110, w)) + 'px'
})

/* ---------------- 源码模式（可直接编辑的 Markdown 纯文本） ---------------- */

/** 纯文本区当前文本：源码态下它就是「编辑器的值」（getValue / commit / print 都走这里） */
const srcText = ref('')
/** 每条逻辑行占几个视觉行（软换行后仍要对齐行号） */
const gutterRows = ref<number[]>([])
/** 单行像素高度（从计算样式量出来，行号与文本才能完全对齐） */
const srcLH = ref(24)
/** 行号 gutter 的滚动偏移 */
const gutterShift = ref(0)
/** 进入源码态时的笔记标识：切笔记后旧文本已过期，不能再回填到 Vditor */
let srcOwner = ''

function noteKey(n: Note | null): string {
  if (!n) return ''
  return n.draft ? 'draft:' + (n.dir || '') : 'note:' + n.id
}

/** 从 state.note.content 初始化源码文本（进入源码态 / 源码态下换笔记） */
function loadSource() {
  clearImageSelection()
  const n = state.note
  const raw = n?.content || ''
  // Vditor / Lute 会把空文档规范化成 "\n"：纯文本区按「空」处理，才显得出占位文案
  const text = raw.trim() ? raw : ''
  if (n && n.content !== text) n.content = text
  srcText.value = text
  srcOwner = noteKey(n)
  gutterShift.value = 0
  nextTick(() => {
    const ta = srcRef.value
    if (!ta) return
    ta.scrollTop = 0
    growSource()
    updateGutter()
    ta.focus()
  })
}

/** 纯文本区随内容自动增高，让整页自然滚动（不出现内部滚动条） */
function growSource() {
  const ta = srcRef.value
  if (!ta) return
  ta.style.height = 'auto'
  ta.style.height = ta.scrollHeight + 'px'
}

/**
 * 重算每条逻辑行占几个视觉行。
 * textarea 会把长行软换行，直接按行数排行号会错位，所以用一个隐藏镜像 div
 * （同宽度 / 同字体 / 同换行规则）逐行量高度，换成「占几行」再给行号定高。
 */
function updateGutter() {
  const ta = srcRef.value
  if (!ta) return
  const cs = getComputedStyle(ta)
  const lh = parseFloat(cs.lineHeight) || 24
  srcLH.value = lh
  const width = ta.clientWidth || 320
  const mirror = document.createElement('div')
  mirror.style.cssText =
    'position:absolute;left:-9999px;top:0;visibility:hidden;box-sizing:border-box;padding:0;margin:0;' +
    'white-space:pre-wrap;overflow-wrap:break-word;word-break:break-word;' +
    `width:${width}px;font-family:${cs.fontFamily};font-size:${cs.fontSize};` +
    `line-height:${cs.lineHeight};letter-spacing:${cs.letterSpacing};`
  document.body.appendChild(mirror)
  const lines = srcText.value.split('\n')
  const rows: number[] = []
  for (const line of lines) {
    mirror.textContent = line === '' ? '\u200b' : line
    const h = mirror.getBoundingClientRect().height
    rows.push(Math.max(1, Math.round(h / lh)))
  }
  mirror.remove()
  gutterRows.value = rows
}

function onSrcInput(e: Event) {
  const ta = e.target as HTMLTextAreaElement
  srcText.value = ta.value
  // 与 IR 编辑同一条路径：写回 state.note.content 并标 dirty / 保存状态
  onEditorInput(ta.value)
  growSource()
  updateGutter()
}

function onSrcScroll() {
  const ta = srcRef.value
  gutterShift.value = ta ? ta.scrollTop : 0
}

/** 源码模式 Ctrl+D 复制行 / Esc 退出到正常视图 */
function onSrcKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    void toggleSource()
    return
  }
  const mod = e.ctrlKey || e.metaKey
  if (!mod || e.altKey || e.shiftKey) return
  if (e.key.toLowerCase() !== 'd') return
  const ta = srcRef.value
  if (!ta) return
  e.preventDefault()
  const val = ta.value
  const s = ta.selectionStart ?? 0
  const en = ta.selectionEnd ?? s
  const lineStart = s > 0 ? val.lastIndexOf('\n', s - 1) + 1 : 0
  let lineEnd = val.indexOf('\n', en)
  if (lineEnd < 0) lineEnd = val.length
  const chunk = val.slice(lineStart, lineEnd)
  const insert = '\n' + chunk
  const col = s - lineStart
  ta.focus()
  ta.setSelectionRange(lineEnd, lineEnd)
  // 优先用 execCommand 走原生输入管线，保留 textarea 的撤销栈
  let ok = false
  try {
    ok = document.execCommand('insertText', false, insert)
  } catch {
    ok = false
  }
  if (!ok) {
    ta.setRangeText(insert, lineEnd, lineEnd, 'end')
    ta.dispatchEvent(new Event('input', { bubbles: true }))
  }
  const pos = lineEnd + 1 + col
  ta.setSelectionRange(pos, pos)
}

/* ---------------- 标题栏（元信息行内标题输入） ---------------- */

function onTitleInputEvent(e: Event) {
  updateTitle((e.target as HTMLInputElement).value)
}

function onTitleBlur() {
  // 与「光标离开编辑器即保存」一致：标题栏失焦时把未保存改动落盘
  if (state.dirty || hasPendingEdit()) void commit()
}

function onTitleEnter(e: KeyboardEvent) {
  if (e.isComposing) return
  ;(e.target as HTMLInputElement).blur()
}

/** 光标离开纯文本区也落盘一次，体验与 IR 编辑一致 */
function onSrcBlur() {
  if (!state.sourceMode) return
  if (state.dirty || hasPendingEdit()) void commit()
}

function onWinResize() {
  if (selectedImgEl) updateImgOverlay()
  if (!state.sourceMode) return
  growSource()
  updateGutter()
}

function themePair(t: 'dark' | 'light'): ['dark' | 'classic', string] {
  return t === 'dark' ? ['dark', 'dark'] : ['classic', 'light']
}

function applyTheme() {
  if (!vd || !ready) return
  const [theme, contentTheme] = themePair(resolvedTheme())
  vd.setTheme(theme, contentTheme)
}

function loadNote() {
  if (!vd || !ready) return
  clearImageSelection()
  const md = state.note?.content || ''
  vd.setValue(md, true)
  // 打开 / 切换已有笔记 → 锁定；新建草稿 → 不锁直接可写
  // （setValue 会重写 DOM，锁定属性要下一帧补回去）
  locked.value = !state.note?.draft
  nextTick(applyLock)
  // Lute 回写会做规范化（折叠空行、补末尾换行等）：把规范化后的文本当作当前基线，
  // 避免「刚打开就被判定为有未保存改动」。真正保存时写的是 getValue()。
  if (state.note) {
    const norm = vd.getValue()
    if (state.note.content !== norm) state.note.content = norm
  }
}

const api: EditorApi = {
  getValue() {
    // 源码态下纯文本区才是「当前值」：commit / saveNow / printNote 都要拿到它
    if (state.sourceMode) return srcText.value
    if (vd && ready) {
      try {
        return vd.getValue()
      } catch {
        return state.note?.content || ''
      }
    }
    return state.note?.content || ''
  },
  setValue(v: string) {
    if (state.sourceMode) {
      srcText.value = v
      nextTick(() => {
        growSource()
        updateGutter()
      })
      return
    }
    if (vd && ready) vd.setValue(v, true)
  },
  focus() {
    if (state.sourceMode) {
      srcRef.value?.focus()
      return
    }
    // 锁定态不自动聚焦：openNote / 启动恢复 / 源码返回都不抢焦点；需要编辑时显式解锁
    if (isLocked.value) return
    if (vd && ready) vd.focus()
  },
  unlock() {
    if (state.sourceMode) return
    unlockEditor()
    if (vd && ready) vd.focus()
  },
  runAction(kind: string, arg?: TableSize) {
    if (state.sourceMode) return
    // 锁定态点击工具条：先解锁（commands.runAction 内部会恢复上次编辑光标并聚焦），再执行格式命令
    if (isLocked.value) unlockEditor()
    // 图片按钮：不再插占位地址，直接唤系统相册/文件选择器，选完即上传插入
    if (kind === 'image') {
      openImagePicker()
      return
    }
    if (vd && ready) runAction(vd, kind as MdAction, arg)
  },
  setTheme(t) {
    if (!vd || !ready) return
    const [theme, contentTheme] = themePair(t)
    vd.setTheme(theme, contentTheme)
  },
}

/** 当前 window 选区是否落在 IR 编辑区里 */
function hasEditorSelection(): boolean {
  const root = mountRef.value
  if (!root) return false
  const sel = window.getSelection()
  if (!sel || sel.rangeCount === 0) return false
  const range = sel.getRangeAt(0)
  return root.contains(range.commonAncestorContainer)
}

/**
 * 清空落在编辑器里的选区。
 * Vditor 在失焦后会把文本选区留在 DOM 上，回到编辑器时仍旧整片高亮，
 * 看起来像还选中着文本（其实光标位置已经变了），所以失焦时先清掉选区。
 * 源码模式的选区在 textarea 内部，与 window 选区无关，这里不动它。
 */
function clearEditorSelection() {
  if (state.sourceMode) return
  if (!hasEditorSelection()) return
  const sel = window.getSelection()
  if (sel) sel.removeAllRanges()
}

/** 持续记录编辑区最近一次选区（点标题栏等失焦后再点工具条可恢复到上次光标） */
function onSelectionChange() {
  if (!ready || !vd || state.sourceMode) return
  rememberEditorSelection(irRootEl())
}

/**
 * 捕获阶段处理列表键盘交互（先于 Vditor 自己的 keydown）：
 * Tab / Shift+Tab 任意光标位置都能缩进 / 反缩进当前列表项；
 * 行首 Backspace 取消列表标记而不是与上一项合并文字。
 */
function onEditorKeydownCapture(e: KeyboardEvent) {
  if (!ready || !vd || state.sourceMode || !state.note || e.isComposing) return
  // 编辑器右键菜单打开时，Esc 交给全局关闭菜单，不触发重新锁定
  if (state.edMenu.show) return
  if (e.key === 'Escape' && !isLocked.value && !state.note.draft) {
    // Esc：重新锁定并清掉选区 / 光标（与失焦等效，顺带落盘）
    // 不阻断冒泡：工具条二级菜单 / 弹窗 / 命令面板也靠 Esc 关闭
    e.preventDefault()
    lockEditor()
    const sel = window.getSelection()
    if (sel) sel.removeAllRanges()
    if (state.dirty || hasPendingEdit()) void commit()
    return
  }
  if (isLocked.value) return
  if (e.ctrlKey || e.metaKey || e.altKey) return
  if (e.key === 'Tab') {
    if (handleListTab(vd, e.shiftKey)) {
      e.preventDefault()
      e.stopPropagation()
    }
    return
  }
  if (e.key === 'Backspace' && !e.shiftKey) {
    if (handleListBackspace(vd)) {
      e.preventDefault()
      e.stopPropagation()
    }
  }
}

/** 鼠标 / 键盘操作后立刻记下光标，避免紧接着点标题栏时 selectionchange 还没来得及触发 */
function onEditorCaretSettled() {
  if (!ready || !vd || state.sourceMode) return
  rememberEditorSelection(irRootEl())
}

/* ---------------- 窗口回到前台：自动刷新当前已打开笔记 ---------------- */

let refreshing = false

/** 焦点回到窗口 / 标签页重新可见：笔记若在别处被改动（其他标签页、外部编辑）则静默刷新 */
async function refreshIfChanged() {
  const n = state.note
  if (!n || n.draft || state.sourceMode || state.view !== 'editor') return
  if (state.dirty || hasPendingEdit() || refreshing) return
  refreshing = true
  try {
    const fresh = await http.getNote(n.id)
    if (!state.note || state.note.id !== n.id || state.note.draft) return
    if (state.dirty || hasPendingEdit()) return
    if (
      fresh.title === state.note.title &&
      fresh.content === state.note.content &&
      fresh.updated === state.note.updated
    ) {
      return
    }
    state.note = { ...fresh, title: fresh.title || '', draft: false }
    // 走统一的切笔记路径：重灌 Vditor、基线同步、锁定态回到只读
    state.docVersion++
    void refreshTree().catch(() => {
      /* 树刷新失败不影响正文 */
    })
  } catch {
    /* 刷新失败保持当前内容，不打扰编辑 */
  } finally {
    refreshing = false
  }
}

function onWindowFocus() {
  void refreshIfChanged()
}

/** 切到别的应用 / 标签页 / 页面被隐藏：把编辑器里残留的选区一并清掉；回来时尝试刷新 */
function onVisibilityChange() {
  if (document.visibilityState === 'hidden') clearEditorSelection()
  else void refreshIfChanged()
}

/** 切到别的应用 / 标签页：把编辑器里残留的选区一并清掉 */
function onWindowBlur() {
  clearEditorSelection()
}

/* ---------------- 手机端「同版锁定」（B 方案） ---------------- */

/** IR 的 contenteditable 根节点（Vditor 把 pre.vditor-reset 当作可编辑区）。 */
function irRootEl(): HTMLElement | null {
  return mountRef.value?.querySelector('.vditor-ir pre.vditor-reset') as HTMLElement | null
}

/**
 * 把锁定状态落到 DOM 上。
 * 锁定时 pre.vditor-reset 设为 contenteditable="false" 并加 is-locked 类（版式不变、不可输入）；
 * 解锁 / 桌面端恢复成 contenteditable="true"。
 */
function applyLock() {
  const el = irRootEl()
  if (!el) return
  const lock = isLockedNow()
  if (lock) {
    el.setAttribute('contenteditable', 'false')
    el.classList.add('is-locked')
  } else {
    el.setAttribute('contenteditable', 'true')
    el.classList.remove('is-locked')
  }
  el.dataset.locked = lock ? 'true' : 'false'
}

/** 纯函数版锁定判定（供 DOM 同步与事件处理使用） */
function isLockedNow(): boolean {
  return locked.value && !!state.note && !state.note.draft
}

/** 进入锁定：先记下最后光标、收掉选区 / 焦点，再切 DOM（锁定时不产生任何内容改动）。草稿不锁。 */
function lockEditor() {
  if (!state.note || state.note.draft) return
  rememberEditorSelection(irRootEl())
  locked.value = true
  const sel = window.getSelection()
  if (sel) sel.removeAllRanges()
  const el = irRootEl()
  if (el && document.activeElement === el) el.blur()
  applyLock()
}

/** 解除锁定：内容可编辑（手机端同时出现「完成」按钮）。 */
function unlockEditor() {
  if (!state.note) return
  locked.value = false
  applyLock()
}

/**
 * 在 (x, y) 处放一个折叠光标并聚焦编辑区。
 * 优先用浏览器的点击定位 API 反查 range（Chrome/Safari: caretRangeFromPoint，
 * Firefox: caretPositionFromPoint）；拿不到就退到文末。
 */
function caretAtPoint(el: HTMLElement, x: number, y: number) {
  const sel = window.getSelection()
  if (!sel) return
  let range: Range | null = null
  const doc = document as Document & {
    caretRangeFromPoint?: (x: number, y: number) => Range | null
    caretPositionFromPoint?: (x: number, y: number) => { offsetNode: Node; offset: number } | null
  }
  if (typeof doc.caretRangeFromPoint === 'function') {
    range = doc.caretRangeFromPoint(x, y)
  } else if (typeof doc.caretPositionFromPoint === 'function') {
    const pos = doc.caretPositionFromPoint(x, y)
    if (pos && pos.offsetNode) {
      range = document.createRange()
      range.setStart(pos.offsetNode, pos.offset)
      range.collapse(true)
    }
  }
  if (range && el.contains(range.startContainer)) {
    range.collapse(true)
    sel.removeAllRanges()
    sel.addRange(range)
    return
  }
  // 兜底：光标放到正文末尾（折叠，不留选区）
  const fallback = document.createRange()
  fallback.selectNodeContents(el)
  fallback.collapse(false)
  sel.removeAllRanges()
  sel.addRange(fallback)
}

/** 上次由「锁定态 mousedown」解锁的时间戳：用于吞掉同一次点击后续补发的 click（防链接跳转） */
let unlockedByDownAt = 0

/** 解锁并把折叠光标放到 (x, y) 处（点空白处兜底到文末） */
function unlockAtPoint(x: number, y: number) {
  unlockEditor()
  nextTick(() => {
    const target = irRootEl()
    if (!target) return
    target.focus({ preventScroll: true })
    caretAtPoint(target, x, y)
  })
}

/**
 * 锁定态下在编辑区 mousedown：立刻解锁 + 定位光标（桌面与移动统一）。
 * 用捕获阶段：阻止浏览器默认行为（链接触发跳转、拖选文字），不留给 Vditor 的原生点击处理。
 */
function onEditorMousedownCapture(e: MouseEvent) {
  if (state.sourceMode || !state.note) return
  // 左键点在图片上：进入图片选中态，不进入源码、不解锁编辑
  if (e.button === 0) {
    const img = imageFromEvent(e)
    if (img) {
      e.preventDefault()
      e.stopPropagation()
      if (state.edMenu.show) closeNoteCtx()
      selectImage(img)
      return
    }
  }
  if (!isLockedNow()) return
  if (e.button !== 0) return
  // 只阻止默认行为（链接跳转 / 拖选），不阻断冒泡：外部菜单（导出 / 设置 / 右键菜单）靠 document mousedown 关闭
  e.preventDefault()
  unlockedByDownAt = Date.now()
  unlockAtPoint(e.clientX, e.clientY)
}

/**
 * 捕获阶段 click：吞掉「解锁那一下」的 click（防止链接跳转 / 选中文字），
 * 并兜底处理只有 click 没有 mousedown 的情况（脚本直接触发）。
 */
function onLockedClick(e: MouseEvent) {
  if (state.sourceMode) return
  // 图片点击：由图片选中式交互接管，阻止 Vditor 选中图片 URL marker（不再切到图片源码）
  if (e.button === 0) {
    const img = imageFromEvent(e)
    if (img) {
      e.preventDefault()
      e.stopPropagation()
      if (selectedImgEl !== img) selectImage(img)
      return
    }
  }
  if (isLockedNow()) {
    e.preventDefault()
    e.stopPropagation()
    unlockedByDownAt = Date.now()
    unlockAtPoint(e.clientX, e.clientY)
    return
  }
  if (Date.now() - unlockedByDownAt < 350) {
    unlockedByDownAt = 0
    e.preventDefault()
    e.stopPropagation()
  }
}

/** 点击图片 / 操作条以外的地方：取消图片选中 */
function onDocMousedownCapture(e: MouseEvent) {
  if (!selectedImgEl) return
  const t = e.target as Element | null
  if (t && typeof t.closest === 'function') {
    if (t.closest('.img-float') || t.closest('.img-badge')) return
    // 菜单项（另存为 / 替换 / 删除…）依赖当前选中图片，点菜单不能清掉选中态
    if (t.closest('#edCtx')) return
    if (t.tagName === 'IMG' && mountRef.value?.contains(t)) return
    if (t.closest('.vditor-ir__node[data-type="img"]') && mountRef.value?.contains(t)) return
  }
  clearImageSelection()
}

/** 图片选中态下的全局按键：Delete / Backspace 直接删除图片、Esc 取消选中 */
function onDocKeydownCapture(e: KeyboardEvent) {
  if (!selectedImgEl || e.isComposing) return
  if (e.key === 'Escape') {
    if (state.edMenu.show) return // 先由全局 Esc 关闭右键菜单
    e.preventDefault()
    e.stopPropagation()
    clearImageSelection()
    return
  }
  if (e.key === 'Delete' || e.key === 'Backspace') {
    if (e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return
    const ae = document.activeElement as HTMLElement | null
    if (ae && (ae.tagName === 'INPUT' || ae.tagName === 'TEXTAREA')) return
    if (ae && ae.isContentEditable && !mountRef.value?.contains(ae)) return
    e.preventDefault()
    e.stopPropagation()
    deleteSelectedImage()
  }
}

function onWinScrollCapture() {
  if (selectedImgEl) updateImgOverlay()
}

/* ---------------- 编辑器右键菜单：超链接（渲染态） ---------------- */

/** 右键命中的链接节点（编辑网址时用来回写 URL） */
let ctxLinkNode: HTMLElement | null = null

/** 编辑网址浮层 */
const linkEdit = ref({ show: false, x: 0, y: 0, value: '' })
const linkEditRef = ref<HTMLInputElement | null>(null)

function linkNodeFromEvent(e: Event): HTMLElement | null {
  const root = irRootEl()
  if (!root) return null
  let t = e.target as Node | null
  if (t && t.nodeType === Node.TEXT_NODE) t = t.parentNode
  const el = t as HTMLElement | null
  if (!el || typeof el.closest !== 'function') return null
  const node = el.closest('.vditor-ir__node[data-type="a"]') as HTMLElement | null
  return node && root.contains(node) ? node : null
}

function linkHrefOf(node: HTMLElement): string {
  const m = node.querySelector(':scope > .vditor-ir__marker--link')
  return (m?.textContent || '').trim()
}

/** 右键链接：弹出「打开网址 / 复制网址 / 编辑网址」三项菜单（左键仍是普通光标定位） */
function onEditorContextMenu(e: MouseEvent) {
  if (state.sourceMode || !ready || !state.note) return
  // 图片右键（需求 14）：选中该图并弹出图片菜单
  const img = imageFromEvent(e)
  if (img) {
    e.preventDefault()
    e.stopPropagation()
    selectImage(img)
    ctxImgEl = img
    state.edMenu = {
      show: true,
      x: Math.max(6, Math.min(e.clientX, window.innerWidth - 190)),
      y: Math.max(6, Math.min(e.clientY, window.innerHeight - 214)),
      kind: 'image',
      href: '',
      src: img.getAttribute('src') || '',
      alt: img.getAttribute('alt') || '',
      row: -1,
      col: -1,
    }
    return
  }
  // 表格右键（需求 22）：仅当落点在 td / th 内时接管
  const cell = tableCellFromEvent(e)
  if (cell) {
    openTableMenu(e, cell)
    return
  }
  const node = linkNodeFromEvent(e)
  if (!node) return
  e.preventDefault()
  e.stopPropagation()
  ctxLinkNode = node
  const href = linkHrefOf(node)
  if (!href) return
  state.edMenu = {
    show: true,
    x: Math.max(6, Math.min(e.clientX, window.innerWidth - 190)),
    y: Math.max(6, Math.min(e.clientY, window.innerHeight - 140)),
    kind: 'link',
    href,
    src: '',
    alt: '',
    row: -1,
    col: -1,
  }
}

async function copyPlainText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    /* 降级到 execCommand */
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.cssText = 'position:fixed;left:-9999px;top:0;opacity:0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    ta.remove()
    return ok
  } catch {
    return false
  }
}

function onLinkOpen() {
  const href = state.edMenu.href
  closeNoteCtx()
  if (!/^(https?:|mailto:)/i.test(href)) {
    toast('无法打开该链接：' + href)
    return
  }
  window.open(href, '_blank', 'noopener,noreferrer')
}

function onLinkCopy() {
  const href = state.edMenu.href
  closeNoteCtx()
  void copyPlainText(href).then((ok) => toast(ok ? '已复制网址' : '复制失败'))
}

function onLinkEdit() {
  const node = ctxLinkNode
  const href = state.edMenu.href
  closeNoteCtx()
  if (!node || !node.isConnected) {
    toast('链接已失效，请重新选择')
    return
  }
  const rect = node.getBoundingClientRect()
  const w = 300
  const left = Math.max(8, Math.min(rect.left, window.innerWidth - w - 8))
  const top = Math.max(8, Math.min(rect.bottom + 6, window.innerHeight - 84))
  linkEdit.value = { show: true, x: left, y: top, value: href }
  nextTick(() => {
    const inp = linkEditRef.value
    if (!inp) return
    inp.focus()
    inp.select()
  })
}

function closeLinkEdit() {
  linkEdit.value.show = false
}

/** 应用新网址：只改链接节点的 URL marker 文本，渲染态不变；同步一份 Markdown 基线并标记未保存 */
function applyLinkEdit() {
  const node = ctxLinkNode
  const raw = linkEdit.value.value.trim()
  if (!node || !node.isConnected) {
    closeLinkEdit()
    return
  }
  if (!raw) {
    toast('网址不能为空')
    return
  }
  if (raw === state.edMenu.href) {
    closeLinkEdit()
    return
  }
  const marker = node.querySelector(':scope > .vditor-ir__marker--link')
  closeLinkEdit()
  if (!marker || !vd || !ready) return
  marker.textContent = raw
  try {
    onEditorInput(vd.getValue())
  } catch {
    /* ignore */
  }
  toast('已更新链接网址')
}

function onLinkEditKeydown(e: KeyboardEvent) {
  if (e.key === 'Enter') {
    e.preventDefault()
    applyLinkEdit()
  } else if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    closeLinkEdit()
  }
}

/* ---------------- 编辑器图片选中式交互（需求 14 · 方案 A） ---------------- */

interface ImgOverlay {
  badgeX: number
  badgeY: number
  barX: number
  barY: number
  label: string
}

const imgOverlay = ref<ImgOverlay | null>(null)
let selectedImgEl: HTMLImageElement | null = null
let ctxImgEl: HTMLImageElement | null = null
const imgReplaceRef = ref<HTMLInputElement | null>(null)
let replaceImgEl: HTMLImageElement | null = null

function imageFromEvent(e: Event): HTMLImageElement | null {
  const root = irRootEl()
  const t = e.target as HTMLElement | null
  if (!root || !t || typeof t.closest !== 'function') return null
  const img =
    t.tagName === 'IMG'
      ? (t as HTMLImageElement)
      : (t.closest('.vditor-ir__node[data-type="img"]')?.querySelector('img') as HTMLImageElement | null)
  if (!img || !root.contains(img)) return null
  return img
}

/** 按选中图片的实时位置更新角标与悬浮操作条（fixed 定位，滚动 / 缩放时跟随） */
function updateImgOverlay() {
  const el = selectedImgEl
  const root = irRootEl()
  if (!el || !el.isConnected || !root || !root.contains(el)) {
    if (imgOverlay.value) imgOverlay.value = null
    return
  }
  const rect = el.getBoundingClientRect()
  if (
    rect.width === 0 ||
    rect.bottom < -8 ||
    rect.top > window.innerHeight + 8 ||
    rect.right < 0 ||
    rect.left > window.innerWidth
  ) {
    if (imgOverlay.value) imgOverlay.value = null
    return
  }
  const nw = el.naturalWidth || Math.round(rect.width)
  const nh = el.naturalHeight || Math.round(rect.height)
  const badgeY = rect.top >= 32 ? rect.top - 28 : rect.top + 6
  const barW = 232
  const barX = Math.max(8, Math.min(rect.right - barW, window.innerWidth - barW - 8))
  let barY = rect.bottom - 8 - 32
  if (barY < 8) barY = rect.bottom + 6
  if (barY > window.innerHeight - 40) barY = window.innerHeight - 40
  imgOverlay.value = {
    badgeX: Math.max(8, Math.round(rect.left) - 2),
    badgeY: Math.round(badgeY),
    barX: Math.round(barX),
    barY: Math.round(barY),
    label: `已选中 · 图片 ${nw} × ${nh}`,
  }
}

function clearImageSelection() {
  if (selectedImgEl) {
    selectedImgEl.classList.remove('img-selected')
    selectedImgEl = null
  }
  if (imgOverlay.value) imgOverlay.value = null
  ctxImgEl = null
}

function selectImage(img: HTMLImageElement) {
  const root = irRootEl()
  if (!root || !root.contains(img)) return
  const node = img.closest('.vditor-ir__node[data-type="img"]') as HTMLElement | null
  node?.classList.remove('vditor-ir__node--expand')
  if (selectedImgEl === img) {
    updateImgOverlay()
    return
  }
  if (selectedImgEl) selectedImgEl.classList.remove('img-selected')
  selectedImgEl = img
  img.classList.add('img-selected')
  const sel = window.getSelection()
  if (sel) sel.removeAllRanges()
  updateImgOverlay()
}

function downloadFile(filename: string, blob: Blob) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.style.display = 'none'
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  window.setTimeout(() => URL.revokeObjectURL(url), 2000)
}

function imageFileParts(el: HTMLImageElement): { base: string; ext: string } {
  const raw = el.getAttribute('src') || ''
  const alt = (el.getAttribute('alt') || '').trim()
  let ext = 'png'
  let fromName = ''
  try {
    const path = new URL(raw, location.href).pathname
    const m = path.match(/\.([a-zA-Z0-9]{2,5})$/)
    if (m) ext = m[1].toLowerCase()
  } catch {
    /* ignore */
  }
  try {
    fromName = decodeURIComponent((raw.split('/').pop() || '').replace(/\.[^.]+$/, ''))
  } catch {
    fromName = ''
  }
  const base = (alt || fromName || 'image').replace(/[\\/:*?"<>|]/g, '').trim() || 'image'
  return { base, ext }
}

/** 另存为…：下载原图文件（保留原扩展名，默认用 alt 或雪花文件名） */
async function saveImageAs(el: HTMLImageElement) {
  const src = el.currentSrc || el.src || el.getAttribute('src') || ''
  if (!src) return
  const { base, ext } = imageFileParts(el)
  try {
    const res = await fetch(src)
    if (!res.ok) throw new Error('读取图片失败')
    const blob = await res.blob()
    downloadFile(base + '.' + ext, blob)
    toast('已另存为 ' + base + '.' + ext)
  } catch (e: any) {
    toast('另存失败：' + (e?.message || e))
  }
}

function imageToPngBlob(el: HTMLImageElement): Promise<Blob> {
  return new Promise((resolve, reject) => {
    try {
      const w = el.naturalWidth || el.width
      const h = el.naturalHeight || el.height
      if (!w || !h) {
        reject(new Error('图片尚未加载完成'))
        return
      }
      const canvas = document.createElement('canvas')
      canvas.width = w
      canvas.height = h
      const c = canvas.getContext('2d')
      if (!c) {
        reject(new Error('无法处理图片'))
        return
      }
      c.drawImage(el, 0, 0)
      canvas.toBlob((b) => (b ? resolve(b) : reject(new Error('导出失败'))), 'image/png')
    } catch (e) {
      reject(e)
    }
  })
}

/** 复制图片：转成 PNG 后写入系统剪贴板（粘贴到 Word / 聊天窗口可直接出图） */
async function copyImageToClipboard(el: HTMLImageElement) {
  try {
    if (!navigator.clipboard || typeof ClipboardItem === 'undefined') {
      throw new Error('浏览器不支持复制图片')
    }
    const blob = await imageToPngBlob(el)
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })])
    toast('已复制图片到剪贴板')
  } catch (e: any) {
    toast('复制失败：' + (e?.message || e))
  }
}

function startReplaceImage(el: HTMLImageElement) {
  replaceImgEl = el
  imgReplaceRef.value?.click()
}

async function onReplaceImageFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  const target = replaceImgEl
  replaceImgEl = null
  if (!file || !target || !target.isConnected || !vd || !ready) return
  try {
    const url = await http.uploadImage(file)
    if (!target.isConnected) return
    const root = irRootEl()
    if (!root || !root.contains(target)) return
    if (isLockedNow()) unlockEditor()
    const node = target.closest('.vditor-ir__node[data-type="img"]') as HTMLElement | null
    // IR 的 Markdown 由 marker 文本还原：URL 与渲染图要一起改
    const linkMarker = node?.querySelector(':scope > .vditor-ir__marker--link')
    if (linkMarker) linkMarker.textContent = url
    target.setAttribute('src', url)
    clearImageSelection()
    const range = document.createRange()
    if (node && node.parentElement) {
      range.setStart(node.parentElement, Array.prototype.indexOf.call(node.parentElement.childNodes, node))
      range.collapse(true)
    } else {
      range.selectNodeContents(root)
      range.collapse(false)
    }
    root.focus({ preventScroll: true })
    const sel = window.getSelection()
    if (sel) {
      sel.removeAllRanges()
      sel.addRange(range)
    }
    pushUndoForEdit()
    root.dispatchEvent(new InputEvent('input', { bubbles: true }))
    toast('已替换图片')
    window.setTimeout(() => {
      const r = irRootEl()
      if (!r) return
      const imgs = Array.from(r.querySelectorAll('img')) as HTMLImageElement[]
      const next = imgs.find((im) => im.getAttribute('src') === url)
      if (next) selectImage(next)
    }, 60)
  } catch (err: any) {
    toast('替换失败：' + (err?.message || err))
  }
}

function deleteSelectedImage() {
  if (selectedImgEl && selectedImgEl.isConnected) deleteImageElement(selectedImgEl)
}

/** 删除图片：先淡出再移除节点，走 Vditor 的 input 管线（可 Ctrl+Z 撤销） */
function deleteImageElement(el: HTMLImageElement) {
  const root = irRootEl()
  if (!el.isConnected || !root || !root.contains(el) || !vd || !ready) return
  if (isLockedNow()) unlockEditor()
  const node = el.closest('.vditor-ir__node[data-type="img"]') as HTMLElement | null
  if (!node || !node.parentElement) return
  const parent = node.parentElement
  const block = parent === root ? node : parent
  const blockParent = block.parentElement || root
  const childIdx = Array.prototype.indexOf.call(blockParent.childNodes, block)
  clearImageSelection()
  el.classList.add('img-removing')
  window.setTimeout(() => {
    if (!node.isConnected) return
    node.remove()
    // 图片所在段落若只剩空白，一并移除（避免留下空段落）
    if (block !== node && block.parentElement === blockParent) {
      const rest = block as HTMLElement
      const hasMedia = !!rest.querySelector('img,table,hr,pre,.vditor-ir__node')
      if (!(rest.textContent || '').replace(/[\u200b\ufeff]/g, '').trim() && !hasMedia) {
        block.remove()
      }
    }
    const range = document.createRange()
    try {
      range.setStart(blockParent, Math.max(0, Math.min(childIdx, blockParent.childNodes.length)))
      range.collapse(true)
    } catch {
      range.selectNodeContents(root)
      range.collapse(false)
    }
    root.focus({ preventScroll: true })
    const sel = window.getSelection()
    if (sel) {
      sel.removeAllRanges()
      sel.addRange(range)
    }
    pushUndoForEdit()
    root.dispatchEvent(new InputEvent('input', { bubbles: true }))
    toast('已删除图片')
  }, 160)
}

function onImgBarAction(act: 'save' | 'copy' | 'replace' | 'delete') {
  const el = selectedImgEl
  if (!el || !el.isConnected) return
  if (act === 'save') void saveImageAs(el)
  else if (act === 'copy') void copyImageToClipboard(el)
  else if (act === 'replace') {
    if (isLockedNow()) unlockEditor()
    startReplaceImage(el)
  } else deleteImageElement(el)
}

function imageForMenu(): HTMLImageElement | null {
  const el = ctxImgEl
  if (!el || !el.isConnected) return null
  return el
}

function onImgOpen() {
  const el = imageForMenu()
  closeNoteCtx()
  if (!el) return
  const src = el.currentSrc || el.src || el.getAttribute('src') || ''
  if (!src) return
  window.open(src, '_blank', 'noopener,noreferrer')
}

function onImgSave() {
  const el = imageForMenu()
  closeNoteCtx()
  if (el) void saveImageAs(el)
}

function onImgCopy() {
  const el = imageForMenu()
  closeNoteCtx()
  if (el) void copyImageToClipboard(el)
}

function onImgReplace() {
  const el = imageForMenu()
  closeNoteCtx()
  if (!el) return
  if (isLockedNow()) unlockEditor()
  startReplaceImage(el)
}

function onImgDelete() {
  const el = imageForMenu()
  closeNoteCtx()
  if (el) deleteImageElement(el)
}

/* ---------------- 表格右键工具菜单（需求 22 · 方案 A：单层分组） ---------------- */

let ctxTableCell: HTMLTableCellElement | null = null

function tableCellFromEvent(e: Event): HTMLTableCellElement | null {
  const root = irRootEl()
  const t = e.target as HTMLElement | null
  if (!root || !t || typeof t.closest !== 'function') return null
  const cell = t.closest('td, th') as HTMLTableCellElement | null
  if (!cell || !root.contains(cell)) return null
  const table = cell.closest('table')
  if (!table || !root.contains(table)) return null
  return cell
}

function openTableMenu(e: MouseEvent, cell: HTMLTableCellElement) {
  e.preventDefault()
  e.stopPropagation()
  clearImageSelection()
  ctxTableCell = cell
  const tr = cell.parentElement as HTMLTableRowElement
  const table = cell.closest('table') as HTMLTableElement
  const rowIdx = Array.from(table.rows).indexOf(tr)
  const colIdx = Array.from(tr.children).indexOf(cell)
  const menuW = 232
  const menuH = 330
  state.edMenu = {
    show: true,
    x: Math.max(6, Math.min(e.clientX, window.innerWidth - menuW - 8)),
    y: Math.max(6, Math.min(e.clientY, window.innerHeight - menuH - 8)),
    kind: 'table',
    href: '',
    src: '',
    alt: '',
    row: rowIdx,
    col: colIdx,
  }
}

function rowCells(row: Element): HTMLTableCellElement[] {
  return Array.from(row.children).filter(
    (c): c is HTMLTableCellElement => c.tagName === 'TD' || c.tagName === 'TH'
  )
}

function pushUndoForEdit() {
  if (!vd || !ready) return
  try {
    vd.vditor.undo?.addToUndoStack(vd.vditor)
  } catch {
    /* ignore */
  }
}

/** 表格结构改完后：把光标放进目标单元格，走 Vditor 的 input 管线重新渲染并记录撤销 */
function settleTableEdit(targetCell: HTMLTableCellElement | null, flash: 'row' | 'col' | null, flashCol = -1) {
  const root = irRootEl()
  if (!root || !vd || !ready) return
  const range = document.createRange()
  if (targetCell && targetCell.isConnected) {
    // 空单元格补一个占位空格：否则 Vditor 的 input 处理会走「仅回调、不重排」的捷径，撤销栈也不记录
    if (!targetCell.querySelector('img,table,hr,pre,.vditor-ir__node') && !(targetCell.textContent || '')) {
      targetCell.textContent = ' '
    }
    range.selectNodeContents(targetCell)
    range.collapse(true)
  } else {
    range.selectNodeContents(root)
    range.collapse(false)
  }
  root.focus({ preventScroll: true })
  const sel = window.getSelection()
  if (sel) {
    sel.removeAllRanges()
    sel.addRange(range)
  }
  pushUndoForEdit()
  root.dispatchEvent(new InputEvent('input', { bubbles: true }))
  if (flash) window.setTimeout(() => flashTableCells(flash, flashCol), 30)
}

function flashTableCells(kind: 'row' | 'col', col: number) {
  const root = irRootEl()
  if (!root) return
  const sel = window.getSelection()
  const node = sel && sel.rangeCount ? sel.getRangeAt(0).startContainer : null
  const el = node ? (node.nodeType === 1 ? (node as HTMLElement) : node.parentElement) : null
  const cell = el?.closest('td, th') as HTMLElement | null
  if (!cell) return
  let cells: HTMLElement[] = []
  if (kind === 'row') {
    const r = cell.closest('tr')
    if (r) cells = rowCells(r) as unknown as HTMLElement[]
  } else {
    const t = cell.closest('table')
    if (t) {
      cells = Array.from(t.rows)
        .map((r) => r.children[col] as HTMLElement | undefined)
        .filter((c): c is HTMLElement => !!c && (c.tagName === 'TD' || c.tagName === 'TH'))
    }
  }
  cells.forEach((c) => {
    c.classList.add('tbl-flash')
    window.setTimeout(() => c.classList.remove('tbl-flash'), 640)
  })
}

function onTableAction(act: 'row-above' | 'row-below' | 'row-del' | 'col-left' | 'col-right' | 'col-del') {
  const cell = ctxTableCell
  closeNoteCtx()
  ctxTableCell = null
  if (!cell || !cell.isConnected || !vd || !ready) return
  const root = irRootEl()
  if (!root || !root.contains(cell)) return
  const table = cell.closest('table') as HTMLTableElement | null
  if (!table) return
  if (isLockedNow()) unlockEditor()

  const tr = cell.parentElement as HTMLTableRowElement
  const rows = Array.from(table.rows)
  const rowIndex = rows.indexOf(tr)
  const cols = rowCells(tr).length
  const colIndex = rowCells(tr).indexOf(cell)
  let targetCell: HTMLTableCellElement | null = null
  let flash: 'row' | 'col' | null = null
  let flashCol = -1

  if (act === 'row-above' || act === 'row-below') {
    if (!cols) return
    const isHead = tr.parentElement?.tagName === 'THEAD'
    const newRow = document.createElement('tr')
    for (let i = 0; i < cols; i++) newRow.appendChild(document.createElement(isHead ? 'th' : 'td'))
    if (isHead) {
      // 表头行上 / 下插入：Markdown 表头行必须保留，新行作为 tbody 第一行
      const tbody = table.tBodies[0] || table.createTBody()
      for (let i = newRow.children.length - 1; i >= 0; i--) {
        newRow.replaceChild(document.createElement('td'), newRow.children[i])
      }
      tbody.insertBefore(newRow, tbody.firstChild)
      targetCell = rowCells(newRow)[Math.min(colIndex, cols - 1)] || null
    } else {
      const ref = act === 'row-above' ? tr : tr.nextSibling
      tr.parentElement!.insertBefore(newRow, ref)
      targetCell = rowCells(newRow)[Math.min(colIndex, cols - 1)] || null
    }
    flash = 'row'
  } else if (act === 'col-left' || act === 'col-right') {
    if (!cols) return
    const at = act === 'col-left' ? colIndex : colIndex + 1
    rows.forEach((r) => {
      const isHead = r.parentElement?.tagName === 'THEAD'
      const el = document.createElement(isHead ? 'th' : 'td')
      const ref = r.children[at] || null
      r.insertBefore(el, ref)
    })
    const sameRow = rows[rowIndex] || tr
    targetCell = rowCells(sameRow)[at] || null
    flash = 'col'
    flashCol = at
  } else if (act === 'row-del') {
    const isHead = tr.parentElement?.tagName === 'THEAD'
    const tbody = table.tBodies[0] || null
    if (isHead) {
      if (!tbody || tbody.rows.length <= 1) {
        toast('至少保留一行（如需删除请用「删除整个表格」）')
        return
      }
      // 删除表头行：把首行正文上移为表头，再移除首行
      const first = tbody.rows[0]
      const headCells = rowCells(tr)
      const firstCells = rowCells(first)
      headCells.forEach((hc, i) => {
        hc.innerHTML = firstCells[i] ? firstCells[i].innerHTML : ''
      })
      first.remove()
      targetCell = headCells[Math.min(colIndex, headCells.length - 1)] || null
      flash = 'row'
    } else {
      if (!tbody || tbody.rows.length <= 1) {
        toast('至少保留一行（如需删除请用「删除整个表格」）')
        return
      }
      const nextRow = (tr.nextElementSibling || tr.previousElementSibling) as HTMLTableRowElement | null
      tr.remove()
      targetCell = nextRow
        ? rowCells(nextRow)[Math.min(colIndex, rowCells(nextRow).length - 1)] || null
        : null
      flash = 'row'
      toast('已删除当前行')
    }
  } else if (act === 'col-del') {
    if (cols <= 1) {
      toast('至少保留一列（如需删除请用「删除整个表格」）')
      return
    }
    rows.forEach((r) => {
      const c = rowCells(r)[colIndex]
      c?.remove()
    })
    const sameRow = rows[rowIndex] || tr
    const left = rowCells(sameRow)
    targetCell = left[Math.min(colIndex, left.length - 1)] || null
    toast(`已删除第 ${colIndex + 1} 列`)
  }
  settleTableEdit(targetCell, flash, flashCol)
}

function onTableDelete() {
  const cell = ctxTableCell
  closeNoteCtx()
  ctxTableCell = null
  if (!cell || !cell.isConnected || !vd || !ready) return
  const table = cell.closest('table') as HTMLTableElement | null
  if (!table) return
  askConfirm('确定删除整张表格？', '删除', () => {
    if (!table.isConnected) return
    const root = irRootEl()
    if (!root || !root.contains(table)) return
    if (isLockedNow()) unlockEditor()
    const idx = Array.from(root.childNodes).indexOf(table)
    table.remove()
    const range = document.createRange()
    try {
      range.setStart(root, Math.max(0, Math.min(idx, root.childNodes.length)))
      range.collapse(true)
    } catch {
      range.selectNodeContents(root)
      range.collapse(false)
    }
    root.focus({ preventScroll: true })
    const sel = window.getSelection()
    if (sel) {
      sel.removeAllRanges()
      sel.addRange(range)
    }
    pushUndoForEdit()
    root.dispatchEvent(new InputEvent('input', { bubbles: true }))
    toast('已删除整个表格')
  })
}

/* ---------------- 复制：渲染态 HTML + Markdown 双格式剪贴板 ---------------- */

function closestHeading(node: Node | null): HTMLElement | null {
  let n: Node | null = node
  while (n) {
    if (n.nodeType === 1 && /^H[1-6]$/.test((n as HTMLElement).tagName)) return n as HTMLElement
    n = n.parentNode
  }
  return null
}

function headingMarkerOf(el: HTMLElement): Element | null {
  for (const child of Array.from(el.children)) {
    if (child.getAttribute('data-type') === 'heading-marker') return child
  }
  return null
}

/** 选中片段起止在标题内部时，cloneContents 可能丢掉行首的 # 标记，按原 DOM 补回来 */
function restoreHeadingMarkers(container: HTMLElement, range: Range) {
  const headings = Array.from(container.querySelectorAll('h1,h2,h3,h4,h5,h6')) as HTMLElement[]
  if (!headings.length) return
  const first = headings[0]
  const startHeading = closestHeading(range.startContainer)
  if (startHeading && first.tagName === startHeading.tagName && !headingMarkerOf(first)) {
    const m = headingMarkerOf(startHeading)
    if (m && first.textContent?.trim()) first.insertBefore(m.cloneNode(true), first.firstChild)
  }
  const last = headings[headings.length - 1]
  const endHeading = closestHeading(range.endContainer)
  if (last !== first && endHeading && last.tagName === endHeading.tagName && !headingMarkerOf(last)) {
    const m = headingMarkerOf(endHeading)
    if (m && last.textContent?.trim()) last.appendChild(m.cloneNode(true))
  }
}

/**
 * 修复「有序列表复制后变成无序 `*`」：
 * 选区从某个列表项中间跨到另一项时，cloneContents 得到的是一组没有 <ol>/<ul> 包裹的裸 <li>，
 * Lute 无法判断有序 / 无序，会统一按 `*` 输出。这里按 data-marker 把连续裸 <li> 重新包回列表，
 * 有序列表保留起始序号（ol start）。
 */
function wrapOrphanListItems(container: HTMLElement) {
  const kids = Array.from(container.childNodes)
  let i = 0
  while (i < kids.length) {
    const cur = kids[i]
    if (cur.nodeType !== 1 || (cur as HTMLElement).tagName !== 'LI') {
      i++
      continue
    }
    const group: HTMLElement[] = []
    let j = i
    while (j < kids.length) {
      const m = kids[j]
      if (m.nodeType === 1 && (m as HTMLElement).tagName === 'LI') {
        group.push(m as HTMLElement)
        j++
      } else break
    }
    const marker = (group[0].getAttribute('data-marker') || '').trim()
    const ordered = /^\d+[.)]$/.test(marker)
    const list = document.createElement(ordered ? 'ol' : 'ul')
    list.setAttribute('data-tight', 'true')
    if (ordered) {
      const start = parseInt(marker, 10)
      if (start > 1) list.setAttribute('start', String(start))
    }
    group[0].parentNode?.insertBefore(list, group[0])
    for (const li of group) list.appendChild(li)
    i = j
  }
}

/** 同步把编辑器里已加载的图片画到 canvas 上转 data URI（canvas.toDataURL 是同步的） */
function imgToDataURL(img: HTMLImageElement): string | null {
  try {
    if (!img.complete || !img.naturalWidth || !img.naturalHeight) return null
    const canvas = document.createElement('canvas')
    canvas.width = img.naturalWidth
    canvas.height = img.naturalHeight
    const ctx = canvas.getContext('2d')
    if (!ctx) return null
    ctx.drawImage(img, 0, 0)
    return canvas.toDataURL('image/png')
  } catch {
    return null
  }
}

function absoluteUrl(src: string): string {
  try {
    return new URL(src, location.href).href
  } catch {
    return src
  }
}

/** 把 HTML 里指向本机附件（/attachments/…）的 <img> 内联成 data: URI，粘贴到 Word 才真正带图 */
function inlineLocalImages(html: string, root: HTMLElement): string {
  const box = document.createElement('div')
  box.innerHTML = html
  const imgs = Array.from(box.querySelectorAll('img'))
  if (!imgs.length) return box.innerHTML
  const loaded = new Map<string, HTMLImageElement>()
  root.querySelectorAll('img').forEach((el) => {
    const im = el as HTMLImageElement
    const raw = im.getAttribute('src') || ''
    if (!raw) return
    loaded.set(raw, im)
    loaded.set(absoluteUrl(raw), im)
  })
  for (const im of imgs) {
    const raw = im.getAttribute('src') || ''
    if (!raw || /^data:/i.test(raw) || !/\/attachments\//.test(raw)) continue
    const srcImg = loaded.get(raw) || loaded.get(absoluteUrl(raw))
    if (!srcImg) continue
    const data = imgToDataURL(srcImg)
    if (data) {
      im.setAttribute('src', data)
      im.removeAttribute('srcset')
    }
  }
  return box.innerHTML
}

/** 把当前选区整理成 { md, html }：md 供纯文本粘贴，html 为渲染后 HTML（本地图片内联） */
function buildClipboardPayload(range: Range): { md: string; html: string } | null {
  if (!vd || !ready) return null
  const root = irRootEl()
  if (!root) return null
  const temp = document.createElement('div')
  temp.appendChild(range.cloneContents())
  restoreHeadingMarkers(temp, range)
  wrapOrphanListItems(temp)
  let md = ''
  try {
    md = vd.vditor.lute.VditorIRDOM2Md(temp.innerHTML)
  } catch {
    return null
  }
  md = md.replace(/\n+$/, '')
  if (!md.trim()) return null
  let html = ''
  try {
    html = vd.vditor.lute.Md2HTML(md) || ''
  } catch {
    html = ''
  }
  if (!html) {
    const box = document.createElement('div')
    box.innerHTML = temp.innerHTML
    box.querySelectorAll('.vditor-ir__marker').forEach((m) => m.remove())
    html = box.innerHTML
  }
  html = inlineLocalImages(html, root)
  return { md: md + '\n', html }
}

/**
 * 捕获阶段拦截复制 / 剪切：Vditor 自己的 copy 会把 text/html 清空（只给 Markdown），
 * 这里统一写「text/html 渲染结果（图片内联）+ text/plain Markdown 原文」双格式。
 */
function onEditorCopyCapture(e: ClipboardEvent) {
  if (state.sourceMode || !ready || !vd || !state.note) return
  const sel = window.getSelection()
  if (!sel || sel.rangeCount === 0 || sel.isCollapsed) return
  const range = sel.getRangeAt(0)
  const root = irRootEl()
  if (!root || !root.contains(range.commonAncestorContainer)) return
  const payload = buildClipboardPayload(range)
  if (!payload) return
  const dt = e.clipboardData
  if (!dt) return
  e.preventDefault()
  e.stopPropagation()
  dt.setData('text/plain', payload.md)
  dt.setData('text/html', payload.html)
  if (e.type === 'cut') {
    try {
      document.execCommand('delete')
    } catch {
      /* ignore */
    }
  }
}

/** 「完成」按钮：收键盘 + 回到锁定态（失焦逻辑会顺带落盘）。 */
function onMobileDone() {
  if (!isMobile.value) return
  lockEditor()
  // 光标也收掉，避免悬在文档上看着像还在编辑
  const sel = window.getSelection()
  if (sel) sel.removeAllRanges()
}

function onEditorFocusOut(e: FocusEvent) {
  if (!ready || !state.note || state.sourceMode) return
  const root = mountRef.value
  if (!root) return
  const next = e.relatedTarget as Node | null
  if (next && root.contains(next)) return
  // 焦点离开编辑器：先记下最后的编辑光标（下次点工具条能接着用），清掉残留选区，再落盘一次
  if (!state.sourceMode) rememberEditorSelection(irRootEl())
  clearEditorSelection()
  // 桌面与移动统一：焦点离开就回到锁定只读态（再点一下才继续写）；草稿不锁
  if (!locked.value && state.note && !state.note.draft) {
    locked.value = true
    applyLock()
  }
  if (state.dirty || hasPendingEdit()) void commit()
}

onMounted(() => {
  bindEditor(api)
  window.addEventListener('resize', onWinResize)
  window.addEventListener('blur', onWindowBlur)
  window.addEventListener('focus', onWindowFocus)
  document.addEventListener('visibilitychange', onVisibilityChange)
  document.addEventListener('selectionchange', onSelectionChange)
  if (!mountRef.value) return
  mountRef.value.addEventListener('focusout', onEditorFocusOut)
  mountRef.value.addEventListener('keyup', onEditorCaretSettled)
  mountRef.value.addEventListener('mouseup', onEditorCaretSettled)
  mountRef.value.addEventListener('contextmenu', onEditorContextMenu)
  // 捕获阶段：超链接 / 图片 / 表格右键菜单、复制双格式剪贴板（先于 Vditor 自己的处理）
  mountRef.value.addEventListener('copy', onEditorCopyCapture, true)
  mountRef.value.addEventListener('cut', onEditorCopyCapture, true)
  // 捕获阶段：列表项 Tab / 行首 Backspace 先于 Vditor 原生按键处理
  mountRef.value.addEventListener('keydown', onEditorKeydownCapture, true)
  // 捕获阶段：锁定态下 mousedown / click 都先走「解锁 + 定位光标」；图片点击走选中式交互
  mountRef.value.addEventListener('mousedown', onEditorMousedownCapture, true)
  mountRef.value.addEventListener('click', onLockedClick, true)
  // 图片选中态：点别处取消选中；删图热键；滚动 / 缩放时角标与操作条跟随
  document.addEventListener('mousedown', onDocMousedownCapture, true)
  document.addEventListener('keydown', onDocKeydownCapture, true)
  window.addEventListener('scroll', onWinScrollCapture, true)
  const theme = resolvedTheme()
  const [vdTheme, contentTheme] = themePair(theme)
  vd = new Vditor(mountRef.value, {
    mode: 'ir',
    cdn: '/vditor',
    value: state.note?.content || '',
    placeholder: '',
    lang: 'zh_CN',
    icon: 'ant',
    theme: vdTheme,
    cache: { enable: false },
    toolbar: [],
    counter: { enable: false },
    height: 'auto',
    minHeight: 0,
    undoDelay: 800,
    preview: {
      delay: 200,
      maxWidth: 800,
      mode: 'editor',
      // 高亮 / 数学 / 图表等按需加载全部关掉（静态资源离线化，禁 CDN）
      hljs: { enable: false, style: 'github' },
      math: { engine: 'KaTeX', inlineDigit: false, macros: {} },
      markdown: {
        autoSpace: false,
        callout: false,
        gfmAutoLink: true,
        codeBlockPreview: false,
        fixTermTypo: false,
        footnotes: true,
        imageCaption: false,
        linkBase: '',
        linkPrefix: '',
        listStyle: false,
        mark: false,
        mathBlockPreview: false,
        paragraphBeginningSpace: false,
        sanitize: true,
        sub: false,
        sup: false,
        toc: false,
      },
      theme: { current: contentTheme, path: '/vditor/dist/css/content-theme' },
      actions: [],
    },
    link: { isOpen: false },
    image: { isPreview: true },
    hint: { parse: true, delay: 200, emoji: {}, emojiPath: '/vditor/dist/images/emoji', extend: [] },
    upload: {
      url: '/api/upload',
      fieldName: 'file',
      accept: 'image/*',
      max: 20 * 1024 * 1024,
      multiple: true,
      filename: (name: string) => name.replace(/[\\/:*?"<>|]/g, '') || 'image',
    },
    outline: { enable: false, position: 'left' },
    resize: { enable: false },
    input: (value: string) => {
      // 正文重渲染后原图片节点可能已被替换：选中态随 DOM 失效一起清掉
      if (selectedImgEl && (!selectedImgEl.isConnected || !irRootEl()?.contains(selectedImgEl))) {
        clearImageSelection()
      }
      onEditorInput(value)
    },
    keydown: (e: KeyboardEvent) => {
      const mod = e.ctrlKey || e.metaKey
      if (!mod || e.altKey) return
      const k = e.key.toLowerCase()
      if (k === 'b') {
        e.preventDefault()
        if (vd) runAction(vd, 'bold')
      } else if (k === 'i') {
        e.preventDefault()
        if (vd) runAction(vd, 'italic')
      } else if (k === 'd' && !e.shiftKey) {
        // 拦截浏览器「加入书签」：改为复制光标所在行
        e.preventDefault()
        if (vd && ready) duplicateLine(vd)
      } else if (k === 'z' && !e.shiftKey) {
        // Vditor 的撤销快照按 undoDelay 防抖入栈：输入后立刻 Ctrl+Z 时，最新一次编辑
        // 还没入栈，撤销会连同上一次编辑一起回退（多撤一次）。这里先把当前状态
        // 强制压栈，再交给 Vditor 自己做撤销。
        if (vd && ready) {
          try {
            vd.vditor.undo?.addToUndoStack(vd.vditor)
          } catch {
            /* ignore */
          }
        }
      }
    },
    after: () => {
      ready = true
      applyTheme()
      loadNote()
      // 进入笔记默认锁定（已有笔记）；只有草稿才直接聚焦可写
      locked.value = !state.note?.draft
      nextTick(applyLock)
      if (state.note && !state.sourceMode && !locked.value) {
        setTimeout(() => {
          if (!state.sourceMode && state.note && !locked.value) vd?.focus()
        }, 30)
      }
    },
  })
})

watch(
  () => state.docVersion,
  () => {
    if (!ready) return
    loadNote()
    playDocIn()
    // 源码态下换笔记：直接换纯文本内容，不要把旧文本回填到 Vditor
    if (state.sourceMode) loadSource()
  }
)

watch(
  () => state.sourceMode,
  (on) => {
    if (on) {
      loadSource()
      return
    }
    // 离开源码态：把纯文本回填 Vditor，IR 编辑继续在同一份内容上
    const text = srcText.value
    srcText.value = ''
    gutterRows.value = []
    gutterShift.value = 0
    if (!vd || !ready) return
    // 切笔记导致的退出（notes 换了人）不能用旧文本覆盖新笔记
    if (noteKey(state.note) !== srcOwner) return
    srcOwner = ''
    vd.setValue(text, true)
    if (state.note) {
      // 与 loadNote 一样，把 Lute 规范化后的文本当作当前基线
      const norm = vd.getValue()
      if (state.note.content !== norm) state.note.content = norm
    }
    // 从源码模式返回 IR：已有笔记重新锁定；草稿保持可写
    locked.value = !state.note?.draft
    nextTick(applyLock)
  }
)

// 断点变化：缩到手机 → 退出源码视图；锁定状态桌面 / 移动统一，不随断点变化
watch(isMobile, (mobile) => {
  if (!ready) return
  if (mobile && state.sourceMode) void toggleSource()
  nextTick(applyLock)
})

// 手机端不提供源码入口（按钮已隐藏）：真进到源码态就立刻退回 IR，别把用户困在源码界面
watch(
  () => state.sourceMode,
  (on) => {
    if (on && isMobile.value) {
      void toggleSource()
      return
    }
    nextTick(applyLock)
  }
)

onBeforeUnmount(() => {
  window.removeEventListener('resize', onWinResize)
  window.removeEventListener('blur', onWindowBlur)
  window.removeEventListener('focus', onWindowFocus)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  document.removeEventListener('selectionchange', onSelectionChange)
  mountRef.value?.removeEventListener('focusout', onEditorFocusOut)
  mountRef.value?.removeEventListener('keyup', onEditorCaretSettled)
  mountRef.value?.removeEventListener('mouseup', onEditorCaretSettled)
  mountRef.value?.removeEventListener('contextmenu', onEditorContextMenu)
  mountRef.value?.removeEventListener('copy', onEditorCopyCapture, true)
  mountRef.value?.removeEventListener('cut', onEditorCopyCapture, true)
  mountRef.value?.removeEventListener('keydown', onEditorKeydownCapture, true)
  mountRef.value?.removeEventListener('mousedown', onEditorMousedownCapture, true)
  mountRef.value?.removeEventListener('click', onLockedClick, true)
  document.removeEventListener('mousedown', onDocMousedownCapture, true)
  document.removeEventListener('keydown', onDocKeydownCapture, true)
  window.removeEventListener('scroll', onWinScrollCapture, true)
  window.clearTimeout(docInTimer)
  bindEditor(null)
  ready = false
  if (vd) {
    vd.destroy()
    vd = null
  }
})

function openImagePicker() {
  if (!vd || !ready || !state.note) return
  savedImgRange = null
  const el = mountRef.value?.querySelector('.vditor-ir pre.vditor-reset') as HTMLElement | null
  const sel = window.getSelection()
  if (el && sel && sel.rangeCount > 0) {
    const r = sel.getRangeAt(0)
    if (el.contains(r.commonAncestorContainer)) savedImgRange = r.cloneRange()
  }
  imgPickRef.value?.click()
}

function altFromFileName(name: string): string {
  return (name || '').replace(/\.[^.\\/]+$/, '').replace(/[[\]\r\n]/g, ' ').trim() || '图片'
}

async function onPickImages(e: Event) {
  const input = e.target as HTMLInputElement
  const files = Array.from(input.files || [])
  input.value = ''
  if (!files.length || !vd || !ready) return
  // 文件选择器会夺走焦点：还原打开前的光标位置
  vd.focus()
  if (savedImgRange && savedImgRange.startContainer.isConnected) {
    const sel = window.getSelection()
    if (sel) {
      sel.removeAllRanges()
      sel.addRange(savedImgRange)
    }
  }
  savedImgRange = null
  let done = 0
  const errs: string[] = []
  for (const f of files) {
    try {
      const url = await http.uploadImage(f)
      if (insertImage(vd, url, altFromFileName(f.name))) done++
      else errs.push((f.name || '图片') + '：插入失败')
    } catch (err: any) {
      errs.push((f.name || '图片') + '：' + (err?.message || err))
    }
  }
  if (done) toast(`已插入 ${done} 张图片`)
  if (errs.length) toast('图片上传失败 · ' + errs[0])
}
</script>

<template>
  <div
    class="editor-wrap"
    id="editorWrap"
    :hidden="!showEditor"
    :class="{ 'is-leaving': state.editorLeaving }"
    :data-locked="isLocked ? 'true' : 'false'"
  >
    <input ref="imgPickRef" id="imgPick" type="file" accept="image/*" multiple hidden @change="onPickImages" />
    <input ref="imgReplaceRef" id="imgReplace" type="file" accept="image/*" hidden @change="onReplaceImageFile" />
    <div class="editor" :class="{ 'doc-in': docIn }">
      <template v-if="state.note">
        <div class="meta-row">
          <span class="dir-pick" id="dirPick" :title="'所在目录：' + currentDir">
            <svg class="i"><use href="#i-folder"></use></svg>
            <span>{{ currentDir }}</span>
          </span>
          <span class="sep">/</span>
          <input
            id="noteTitle"
            class="meta-title"
            type="text"
            :value="state.note.title"
            :style="{ width: titleWidth }"
            placeholder="未命名笔记"
            aria-label="笔记标题"
            autocomplete="off"
            spellcheck="false"
            @input="onTitleInputEvent"
            @keydown.enter="onTitleEnter"
            @blur="onTitleBlur"
          />
          <span class="meta-right">
            <span class="sep">/</span>
            <span id="metaCreated">{{ metaCreated }}</span>
            <span class="sep">·</span>
            <span id="metaWords">{{ metaWords }} 字</span>
          </span>
        </div>
      </template>

      <!-- 编辑器容器始终挂载：Vditor 实例只建一次，切笔记只换值 -->
      <div class="ed" id="edWrap" :hidden="state.sourceMode">
        <div ref="mountRef" class="ed-vditor" id="edVditor"></div>
        <div v-if="showPlaceholder" class="ed-placeholder" aria-hidden="true">开始写正文…</div>
      </div>

      <!-- 源码模式：可直接编辑的 Markdown 纯文本 + 行号 -->
      <div v-if="state.note" class="src" id="srcPane" :hidden="!state.sourceMode">
        <div class="src-wrap" id="srcWrap">
          <div class="src-gutter" aria-hidden="true">
            <div class="src-gutter-inner" :style="{ transform: 'translateY(' + -gutterShift + 'px)' }">
              <span
                v-for="(rows, i) in gutterRows"
                :key="i"
                :style="{ height: rows * srcLH + 'px', lineHeight: srcLH + 'px' }"
                >{{ i + 1 }}</span
              >
            </div>
          </div>
          <textarea
            ref="srcRef"
            id="srcInput"
            class="src-text"
            :value="srcText"
            spellcheck="false"
            autocomplete="off"
            autocapitalize="off"
            placeholder="开始写正文…"
            aria-label="Markdown 源码"
            @input="onSrcInput"
            @blur="onSrcBlur"
            @scroll="onSrcScroll"
            @keydown="onSrcKeydown"
          ></textarea>
        </div>
      </div>

      <!-- 手机端编辑态：收键盘并回到锁定只读（替代键盘上的「完成」） -->
      <button
        v-if="isMobile && !isLocked && state.sourceMode === false && state.note && !state.note.draft"
        type="button"
        class="mobile-done"
        id="mobileDoneBtn"
        aria-label="完成编辑"
        @mousedown.prevent
        @click="onMobileDone"
      >
        完成
      </button>

    </div>

    <!-- 图片选中态：角标 + 悬浮操作条（fixed 定位，随滚动 / 缩放跟随） -->
    <template v-if="imgOverlay">
      <div
        class="img-badge"
        id="imgBadge"
        :style="{ left: imgOverlay.badgeX + 'px', top: imgOverlay.badgeY + 'px' }"
        aria-hidden="true"
      >
        {{ imgOverlay.label }}
      </div>
      <div
        class="img-float"
        id="imgFloat"
        role="toolbar"
        aria-label="图片操作"
        :style="{ left: imgOverlay.barX + 'px', top: imgOverlay.barY + 'px' }"
        @mousedown.prevent.stop
        @contextmenu.prevent
      >
        <button type="button" class="img-act" data-act="save" @click="onImgBarAction('save')">另存为…</button>
        <button type="button" class="img-act" data-act="copy" @click="onImgBarAction('copy')">复制图片</button>
        <button type="button" class="img-act" data-act="replace" @click="onImgBarAction('replace')">替换…</button>
        <button type="button" class="img-act danger" data-act="delete" @click="onImgBarAction('delete')">删除</button>
      </div>
    </template>

    <!-- 编辑器右键菜单：超链接 / 图片 / 表格（渲染态） -->
    <div
      v-if="state.edMenu.show"
      id="edCtx"
      class="ctx-menu ed-ctx"
      role="menu"
      :data-kind="state.edMenu.kind"
      :style="{ left: state.edMenu.x + 'px', top: state.edMenu.y + 'px' }"
      @mousedown.stop
      @contextmenu.prevent
    >
      <template v-if="state.edMenu.kind === 'link'">
        <button class="ctx-item" role="menuitem" data-act="open" @click="onLinkOpen">
          <svg class="i"><use href="#i-external"></use></svg>
          <span>打开网址</span>
        </button>
        <button class="ctx-item" role="menuitem" data-act="copy-url" @click="onLinkCopy">
          <svg class="i"><use href="#i-copy"></use></svg>
          <span>复制网址</span>
        </button>
        <button class="ctx-item" role="menuitem" data-act="edit-url" @click="onLinkEdit">
          <svg class="i"><use href="#i-edit"></use></svg>
          <span>编辑网址</span>
        </button>
      </template>

      <template v-else-if="state.edMenu.kind === 'image'">
        <button class="ctx-item" role="menuitem" data-act="img-open" @click="onImgOpen">
          <svg class="i"><use href="#i-external"></use></svg>
          <span>打开图片</span>
          <kbd class="ctx-kbd">Enter</kbd>
        </button>
        <button class="ctx-item" role="menuitem" data-act="img-save" @click="onImgSave">
          <svg class="i"><use href="#i-save"></use></svg>
          <span>另存为…</span>
          <kbd class="ctx-kbd">Ctrl+S</kbd>
        </button>
        <button class="ctx-item" role="menuitem" data-act="img-copy" @click="onImgCopy">
          <svg class="i"><use href="#i-copy"></use></svg>
          <span>复制图片</span>
        </button>
        <button class="ctx-item" role="menuitem" data-act="img-replace" @click="onImgReplace">
          <svg class="i"><use href="#i-image"></use></svg>
          <span>替换…</span>
        </button>
        <div class="ctx-sep"></div>
        <button class="ctx-item danger" role="menuitem" data-act="img-delete" @click="onImgDelete">
          <svg class="i"><use href="#i-trash"></use></svg>
          <span>删除</span>
          <kbd class="ctx-kbd">Del</kbd>
        </button>
      </template>

      <template v-else-if="state.edMenu.kind === 'table'">
        <div class="ctx-title">行（第 {{ state.edMenu.row + 1 }} 行）</div>
        <button class="ctx-item" role="menuitem" data-act="row-above" @click="onTableAction('row-above')">
          <svg class="i" viewBox="0 0 24 24"><path d="M4 6h16M4 12h16M4 18h16M12 3v3" /></svg>
          <span>在上方插入行</span>
        </button>
        <button class="ctx-item" role="menuitem" data-act="row-below" @click="onTableAction('row-below')">
          <svg class="i" viewBox="0 0 24 24"><path d="M4 6h16M4 12h16M4 18h16M12 21v-3" /></svg>
          <span>在下方插入行</span>
        </button>
        <button class="ctx-item" role="menuitem" data-act="row-del" @click="onTableAction('row-del')">
          <svg class="i" viewBox="0 0 24 24"><path d="M4 6h16M4 12h16M4 18h16M9 9l6 6m0-6-6 6" /></svg>
          <span>删除当前行</span>
        </button>
        <div class="ctx-sep"></div>
        <div class="ctx-title">列（第 {{ state.edMenu.col + 1 }} 列）</div>
        <button class="ctx-item" role="menuitem" data-act="col-left" @click="onTableAction('col-left')">
          <svg class="i" viewBox="0 0 24 24"><path d="M6 4v16M12 4v16M18 4v16M3 12h3" /></svg>
          <span>在左侧插入列</span>
        </button>
        <button class="ctx-item" role="menuitem" data-act="col-right" @click="onTableAction('col-right')">
          <svg class="i" viewBox="0 0 24 24"><path d="M6 4v16M12 4v16M18 4v16M21 12h-3" /></svg>
          <span>在右侧插入列</span>
        </button>
        <button class="ctx-item" role="menuitem" data-act="col-del" @click="onTableAction('col-del')">
          <svg class="i" viewBox="0 0 24 24"><path d="M6 4v16M12 4v16M18 4v16M9 9l6 6m0-6-6 6" /></svg>
          <span>删除当前列</span>
        </button>
        <div class="ctx-sep"></div>
        <button class="ctx-item danger" role="menuitem" data-act="table-del" @click="onTableDelete">
          <svg class="i"><use href="#i-trash"></use></svg>
          <span>删除整个表格</span>
        </button>
      </template>
    </div>

    <!-- 编辑网址：锚定在链接附近的小输入浮层 -->
    <div
      v-if="linkEdit.show"
      id="linkEditPop"
      class="ed-link-edit"
      :style="{ left: linkEdit.x + 'px', top: linkEdit.y + 'px' }"
      @mousedown.stop
    >
      <input
        ref="linkEditRef"
        id="linkEditInput"
        type="text"
        v-model="linkEdit.value"
        placeholder="https://…"
        spellcheck="false"
        autocomplete="off"
        aria-label="编辑链接网址"
        @keydown="onLinkEditKeydown"
        @blur="closeLinkEdit"
      />
      <div class="hint">Enter 保存 · Esc 取消</div>
    </div>
  </div>
</template>
