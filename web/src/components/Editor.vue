<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, watchEffect } from 'vue'
import Vditor from 'vditor'
import {
  bindEditor,
  commit,
  displayDir,
  hasPendingEdit,
  onEditorInput,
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
 * 鼠标 hover 正文只出现一个极淡的「点击编辑」浮层提示，点正文任意位置才解锁并把光标定位到点击处；
 * 失焦 / Esc / 手机端「完成」后重新锁定。新建草稿（state.note.draft）不锁，直接聚焦可写。
 */
const locked = ref(true)

/** 当前是否处于锁定只读态：草稿（新建笔记）永不锁定 */
const isLocked = computed(() => locked.value && !!state.note && !state.note.draft)
// 同步给全局：顶栏保存按钮据此把「已保存」显示为「只读」
watchEffect(() => {
  state.editorLocked = isLocked.value
})

/** 锁定态 hover 正文的极淡提示（跟随指针，零常驻 UI） */
const lockHint = ref({ show: false, x: 0, y: 0 })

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

/** 源码模式 Ctrl+D：复制光标所在行（选中多行时复制这几行），光标落到复制出的行 */
function onSrcKeydown(e: KeyboardEvent) {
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
  const md = state.note?.content || ''
  vd.setValue(md, true)
  // 打开 / 切换已有笔记 → 锁定；新建草稿 → 不锁直接可写
  // （setValue 会重写 DOM，锁定属性要下一帧补回去）
  locked.value = !state.note?.draft
  lockHint.value.show = false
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

/** 切到别的应用 / 标签页 / 页面被隐藏：把编辑器里残留的选区一并清掉 */
function onWindowBlur() {
  clearEditorSelection()
}

function onVisibilityChange() {
  if (document.visibilityState === 'hidden') clearEditorSelection()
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
  lockHint.value.show = false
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
  lockHint.value.show = false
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
  if (state.sourceMode || !isLockedNow()) return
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

/** 锁定态 hover 正文：跟随指针显示极淡的「点击编辑」提示（触屏无 hover 不受影响） */
function onBodyPointerMove(e: PointerEvent) {
  if (!isLockedNow() || state.sourceMode) {
    lockHint.value.show = false
    return
  }
  if (e.pointerType === 'touch') return
  const vw = window.innerWidth
  const vh = window.innerHeight
  lockHint.value = {
    show: true,
    x: Math.max(6, Math.min(e.clientX + 10, vw - 90)),
    y: Math.max(6, Math.min(e.clientY + 12, vh - 36)),
  }
}

function onBodyPointerLeave() {
  lockHint.value.show = false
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
    lockHint.value.show = false
    applyLock()
  }
  if (state.dirty || hasPendingEdit()) void commit()
}

onMounted(() => {
  bindEditor(api)
  window.addEventListener('resize', onWinResize)
  window.addEventListener('blur', onWindowBlur)
  document.addEventListener('visibilitychange', onVisibilityChange)
  document.addEventListener('selectionchange', onSelectionChange)
  if (!mountRef.value) return
  mountRef.value.addEventListener('focusout', onEditorFocusOut)
  mountRef.value.addEventListener('keyup', onEditorCaretSettled)
  mountRef.value.addEventListener('mouseup', onEditorCaretSettled)
  mountRef.value.addEventListener('pointermove', onBodyPointerMove)
  mountRef.value.addEventListener('pointerleave', onBodyPointerLeave)
  // 捕获阶段：列表项 Tab / 行首 Backspace 先于 Vditor 原生按键处理
  mountRef.value.addEventListener('keydown', onEditorKeydownCapture, true)
  // 捕获阶段：锁定态下 mousedown / click 都先走「解锁 + 定位光标」
  mountRef.value.addEventListener('mousedown', onEditorMousedownCapture, true)
  mountRef.value.addEventListener('click', onLockedClick, true)
  const theme = resolvedTheme()
  const [vdTheme, contentTheme] = themePair(theme)
  vd = new Vditor(mountRef.value, {
    mode: 'ir',
    cdn: '/vditor',
    value: state.note?.content || '',
    placeholder: '开始写正文…',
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
  document.removeEventListener('visibilitychange', onVisibilityChange)
  document.removeEventListener('selectionchange', onSelectionChange)
  mountRef.value?.removeEventListener('focusout', onEditorFocusOut)
  mountRef.value?.removeEventListener('keyup', onEditorCaretSettled)
  mountRef.value?.removeEventListener('mouseup', onEditorCaretSettled)
  mountRef.value?.removeEventListener('pointermove', onBodyPointerMove)
  mountRef.value?.removeEventListener('pointerleave', onBodyPointerLeave)
  mountRef.value?.removeEventListener('keydown', onEditorKeydownCapture, true)
  mountRef.value?.removeEventListener('mousedown', onEditorMousedownCapture, true)
  mountRef.value?.removeEventListener('click', onLockedClick, true)
  bindEditor(null)
  ready = false
  if (vd) {
    vd.destroy()
    vd = null
  }
})

function pickDir() {
  if (!state.note) return
  state.dirPopOpen = true
}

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
  <div class="editor-wrap" id="editorWrap" :hidden="!showEditor" :data-locked="isLocked ? 'true' : 'false'">
    <input ref="imgPickRef" id="imgPick" type="file" accept="image/*" multiple hidden @change="onPickImages" />
    <div class="editor">
      <template v-if="state.note">
        <div class="meta-row">
          <button class="dir-pick" id="dirPick" title="移动到其他目录" @click.stop="pickDir">
            <svg class="i"><use href="#i-folder"></use></svg>
            <span>{{ currentDir }}</span>
            <svg class="i" style="width:10px;height:10px;opacity:.5"><use href="#i-chev"></use></svg>
          </button>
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
          <span class="sep">/</span>
          <span id="metaCreated">{{ metaCreated }}</span>
          <span class="sep">·</span>
          <span id="metaWords">{{ metaWords }} 字</span>
        </div>
      </template>

      <!-- 编辑器容器始终挂载：Vditor 实例只建一次，切笔记只换值 -->
      <div class="ed" id="edWrap" :hidden="state.sourceMode">
        <div ref="mountRef" class="ed-vditor" id="edVditor"></div>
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

      <!-- 锁定态 hover 正文的极淡提示：跟随鼠标，不常驻、不遮正文 -->
      <div
        v-if="isLocked && lockHint.show"
        class="ed-lock-hint"
        aria-hidden="true"
        :style="{ left: lockHint.x + 'px', top: lockHint.y + 'px' }"
      >
        点击编辑
      </div>

      <div v-if="state.note" class="editor-hint">
        <span><kbd>Ctrl</kbd>+<kbd>K</kbd> 搜索</span>
        <span><kbd>Ctrl</kbd>+<kbd>E</kbd> {{ state.sourceMode ? '返回编辑' : '源码模式' }}</span>
        <span><kbd>Ctrl</kbd>+<kbd>D</kbd> 复制行</span>
        <span><kbd>Ctrl</kbd>+<kbd>S</kbd> 立即保存</span>
        <span>图片按钮选图 / 粘贴截图 → attachments/</span>
      </div>
    </div>
  </div>
</template>
