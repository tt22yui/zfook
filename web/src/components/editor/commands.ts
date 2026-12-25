import type Vditor from 'vditor'

export type MdAction =
  | 'bold' | 'italic' | 'head' | 'quote' | 'ul' | 'ol' | 'task' | 'code' | 'link' | 'image' | 'table'
  | 'h1' | 'h2' | 'h3' | 'h4' | 'h5' | 'paragraph'

/** 表格尺寸（行 × 列），由工具条二级菜单传入 */
export interface TableSize {
  rows: number
  cols: number
}

/** 表格尺寸上限：菜单网格最多 8×8 */
export const TABLE_MAX = 8

const WBR = '<wbr>'

/** 最近一次落在 IR 编辑区内的选区：点标题栏 / 标签输入后再点工具条时用来恢复光标 */
let lastEditorRange: Range | null = null

/** 记录当前编辑区内的选区（无选区时保持上一次的值） */
export function rememberEditorSelection(el: HTMLElement | null): void {
  if (!el) return
  const r = currentRange(el)
  if (r) lastEditorRange = r.cloneRange()
}

function escHTMLText(s: string): string {
  return s.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c] as string))
}

function editorEl(vd: Vditor): HTMLElement {
  return vd.vditor.ir!.element
}

function lute(vd: Vditor) {
  return vd.vditor.lute
}

function currentRange(el: HTMLElement): Range | null {
  const s = window.getSelection()
  if (!s || s.rangeCount === 0) return null
  const r = s.getRangeAt(0)
  if (!el.contains(r.commonAncestorContainer)) return null
  return r
}

/** 选区所在的最外层内容块（vditor-reset 的直接子元素） */
function topBlock(el: HTMLElement, node: Node | null): HTMLElement | null {
  if (!node) return null
  let cur: Node | null = node
  while (cur && cur.parentNode !== el) cur = cur.parentNode
  if (!cur || cur.nodeType !== 1) return null
  const tag = (cur as HTMLElement).tagName
  if (tag === 'WBR' || tag === 'BR') return null
  return cur as HTMLElement
}

function topBlocks(el: HTMLElement): HTMLElement[] {
  return Array.from(el.children).filter((c): c is HTMLElement => {
    if (c.nodeType !== 1) return false
    const tag = (c as HTMLElement).tagName
    return tag !== 'WBR' && tag !== 'BR'
  })
}

/**
 * 不能直接套列表 / 引用 / 标题前缀的块：
 * Markdown 表格单元格里放不下块级结构，代码块 / 数学块 / HTML 块 / 分割线也不应被改写。
 */
function isProtectedBlock(block: HTMLElement): boolean {
  if (block.tagName === 'TABLE' || block.tagName === 'HR' || block.tagName === 'PRE') return true
  const dt = block.getAttribute('data-type') || ''
  return dt === 'code-block' || dt === 'math-block' || dt === 'html-block'
}

function hasTableBlock(blocks: HTMLElement[]): boolean {
  return blocks.some(isProtectedBlock)
}

function selectedBlocks(el: HTMLElement, r: Range): HTMLElement[] {
  const blocks = topBlocks(el)
  if (!blocks.length) return []
  if (r.collapsed) {
    const b = topBlock(el, r.startContainer)
    if (b) return [b]
    if (r.startContainer === el) {
      const idx = Math.min(Math.max(r.startOffset, 0), blocks.length - 1)
      return [blocks[idx]]
    }
    return [blocks[blocks.length - 1]]
  }
  const sb = topBlock(el, r.startContainer)
  const eb = topBlock(el, r.endContainer)
  let si = sb ? blocks.indexOf(sb) : r.startContainer === el ? r.startOffset : 0
  let ei = eb ? blocks.indexOf(eb) : r.endContainer === el ? r.endOffset - 1 : blocks.length - 1
  if (si < 0) si = 0
  if (ei < 0) ei = 0
  if (ei < si) ei = si
  return blocks.slice(si, Math.min(ei, blocks.length - 1) + 1)
}

function blockMd(vd: Vditor, block: HTMLElement): string {
  return lute(vd)
    .VditorIRDOM2Md(block.outerHTML)
    .replace(/\n+$/, '')
}

/** 块内某边界点之前的纯文本 */
function textBefore(block: HTMLElement, container: Node, offset: number): string {
  const r = document.createRange()
  r.selectNodeContents(block)
  try {
    r.setEnd(container, offset)
  } catch {
    return ''
  }
  return r.toString()
}

/** 块内某边界点之后的纯文本 */
function textAfter(block: HTMLElement, container: Node, offset: number): string {
  const r = document.createRange()
  r.selectNodeContents(block)
  try {
    r.setStart(container, offset)
  } catch {
    return ''
  }
  return r.toString()
}

/** 取某块里被当前选区覆盖到的文本 */
function coveredText(block: HTMLElement, r: Range): string {
  const br = document.createRange()
  br.selectNodeContents(block)
  const out = document.createRange()
  if (r.compareBoundaryPoints(Range.START_TO_START, br) > 0) {
    out.setStart(r.startContainer, r.startOffset)
  } else {
    out.setStart(block, 0)
  }
  if (r.compareBoundaryPoints(Range.END_TO_END, br) < 0) {
    out.setEnd(r.endContainer, r.endOffset)
  } else {
    out.setEnd(block, block.childNodes.length)
  }
  return out.toString()
}

/**
 * 确保有一个可用的编辑区选区并让编辑区获得焦点：
 * 当前焦点在编辑器里就直接用当前选区；焦点在标题栏 / 标签输入等外部时，
 * 恢复最近一次编辑区选区（没有就落到文末），而不是静默什么都不做。
 */
function ensureRange(vd: Vditor): Range | null {
  const el = editorEl(vd)
  let r = currentRange(el)
  if (r) {
    lastEditorRange = r.cloneRange()
    return r
  }
  el.focus()
  if (lastEditorRange && lastEditorRange.startContainer.isConnected && el.contains(lastEditorRange.startContainer)) {
    const s = window.getSelection()
    if (s) {
      s.removeAllRanges()
      s.addRange(lastEditorRange.cloneRange())
    }
    r = currentRange(el)
    if (r) return r
  }
  const s = window.getSelection()
  if (!s) return null
  const range = document.createRange()
  range.selectNodeContents(el)
  range.collapse(false)
  s.removeAllRanges()
  s.addRange(range)
  return currentRange(el)
}

/** 去掉零宽占位字符后的可见文本 */
function stripInvisible(s: string): string {
  return s.replace(/[\u200b\ufeff]/g, '')
}

/** 块内（跳过 Vditor 语法标记）从块首到指定边界点的可见文本长度 */
function visibleOffset(block: HTMLElement, container: Node, offset: number): number {
  const probe = document.createRange()
  try {
    probe.selectNodeContents(block)
    probe.setEnd(container, offset)
  } catch {
    return 0
  }
  const frag = probe.cloneContents()
  frag.querySelectorAll?.('.vditor-ir__marker').forEach((x) => x.remove())
  return stripInvisible(frag.textContent || '').length
}

/** 块的可见文本（跳过 Vditor 语法标记） */
function blockVisibleText(block: HTMLElement): string {
  const clone = block.cloneNode(true) as HTMLElement
  clone.querySelectorAll('.vditor-ir__marker').forEach((x) => x.remove())
  return stripInvisible(clone.textContent || '')
}

interface CaretSnapshot {
  blockIdx: number
  offset: number
  hadText: boolean
}

/** 记录折叠光标所在的顶层块下标与块内可见文本偏移（用于格式切换后还原光标） */
function snapshotCaret(el: HTMLElement, r: Range | null): CaretSnapshot | null {
  if (!r || !r.collapsed) return null
  const blocks = topBlocks(el)
  const block = topBlock(el, r.startContainer)
  if (!block) return null
  const idx = blocks.indexOf(block)
  if (idx < 0) return null
  return {
    blockIdx: idx,
    offset: visibleOffset(block, r.startContainer, r.startOffset),
    hadText: blockVisibleText(block).length > 0,
  }
}

/** 在 root 内按可见文本偏移放置折叠光标（跳过 .vditor-ir__marker 与零宽字符） */
function placeCaretAtVisibleOffset(root: HTMLElement, offset: number): boolean {
  const sel = window.getSelection()
  if (!sel) return false
  let remaining = Math.max(0, offset)
  let last: Text | null = null
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
    acceptNode(n) {
      const p = n.parentElement
      if (p && p.closest('.vditor-ir__marker')) return NodeFilter.FILTER_REJECT
      return NodeFilter.FILTER_ACCEPT
    },
  })
  let node = walker.nextNode() as Text | null
  while (node) {
    const raw = node.nodeValue || ''
    const len = stripInvisible(raw).length
    if (remaining <= len) {
      let idx = 0
      let count = 0
      while (idx < raw.length && count < remaining) {
        if (!/[\u200b\ufeff]/.test(raw[idx])) count++
        idx++
      }
      const range = document.createRange()
      range.setStart(node, idx)
      range.collapse(true)
      sel.removeAllRanges()
      sel.addRange(range)
      return true
    }
    remaining -= len
    last = node
    node = walker.nextNode() as Text | null
  }
  if (last) {
    const range = document.createRange()
    range.setStart(last, last.nodeValue!.length)
    range.collapse(true)
    sel.removeAllRanges()
    sel.addRange(range)
    return true
  }
  const range = document.createRange()
  range.selectNodeContents(root)
  range.collapse(true)
  sel.removeAllRanges()
  sel.addRange(range)
  return true
}

/** 结构切换后把光标放回原来的顶层块 / 文本偏移（多块选区不处理） */
function restoreCaret(el: HTMLElement, snap: CaretSnapshot | null): void {
  if (!snap || !snap.hadText) return
  const blocks = topBlocks(el)
  const block = blocks[Math.min(snap.blockIdx, blocks.length - 1)]
  if (!block) return
  placeCaretAtVisibleOffset(block, snap.offset)
}

/** Vditor 在 input 之后只消费掉第一个 wbr；剩下的那个是“选区终点” */
function selectBetweenWbrs(el: HTMLElement): void {
  const s = window.getSelection()
  if (!s || s.rangeCount === 0) return
  const live = s.getRangeAt(0)
  const scope = topBlock(el, live.startContainer) || el
  const wbr = scope.querySelector('wbr') || el.querySelector('wbr')
  if (!wbr) return
  const r = document.createRange()
  try {
    r.setStart(live.startContainer, live.startOffset)
    r.setEndBefore(wbr)
  } catch {
    return
  }
  wbr.remove()
  s.removeAllRanges()
  s.addRange(r)
}

/**
 * 把当前状态立即压入 Vditor 撤销栈。
 * Vditor 的入栈是 800ms 防抖的：刚按过回车 / 刚打完字就点工具条时，
 * 先把此前编辑收口，Ctrl+Z 才能只撤销工具条这一步，而不是连上次输入一起撤掉。
 * addToUndoStack 会临时插删 wbr 导致文本节点拆分，所以先记下可见光标位置、入栈后还原。
 */
function commitPendingUndo(vd: Vditor): void {
  const el = editorEl(vd)
  const r = currentRange(el)
  if (!r || !r.collapsed) return
  const snap = snapshotCaret(el, r)
  try {
    vd.vditor.undo?.addToUndoStack(vd.vditor)
  } catch {
    /* ignore */
  }
  if (snap) restoreCaret(el, snap)
}

/** 让 Vditor 重新解析当前块（和用户输入走同一条 input 管线，自然进 undo 栈） */
function reparse(vd: Vditor): void {
  const el = editorEl(vd)
  el.focus()
  el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText' }))
}

/**
 * 用一段「带 <wbr> 的 Markdown 原文」替换掉这些块，再交给 Lute 重新渲染。
 * blocks 为空表示空文档：直接在编辑区末尾补一个块，让列表 / 引用 / 标题在空笔记里也能生效。
 */
function replaceBlocks(vd: Vditor, blocks: HTMLElement[], rawMdWithWbr: string, keepSelection: boolean): void {
  const el = editorEl(vd)
  const p = document.createElement('p')
  p.setAttribute('data-block', '0')
  p.innerHTML = rawMdWithWbr
    .split(WBR)
    .map(escHTMLText)
    .join(WBR)
  if (!p.querySelector('wbr')) p.insertAdjacentHTML('beforeend', WBR)
  if (blocks.length) {
    blocks[0].parentNode!.insertBefore(p, blocks[0])
    blocks.forEach((b) => b.remove())
  } else {
    el.appendChild(p)
  }

  const s = window.getSelection()!
  const r = document.createRange()
  r.setStart(p, 0)
  r.collapse(true)
  s.removeAllRanges()
  s.addRange(r)
  reparse(vd)
  if (keepSelection) selectBetweenWbrs(el)
}

/** 行内插入：execCommand 会触发原生 input，Vditor 监听后重渲染当前块 */
function insertInline(el: HTMLElement, html: string): boolean {
  el.focus()
  return document.execCommand('insertHTML', false, html)
}

/** 选中某个 IR 标记（链接/图片的 URL 占位）里的文本 */
function selectMarker(block: HTMLElement, live: Range, selector: string, text: string): boolean {
  const cands = Array.from(block.querySelectorAll<HTMLElement>(selector)).filter((e) => e.textContent === text)
  if (!cands.length) return false
  let pick = cands[cands.length - 1]
  for (const c of cands) {
    const cr = document.createRange()
    cr.selectNodeContents(c)
    if (cr.compareBoundaryPoints(Range.END_TO_START, live) <= 0) pick = c
  }
  pick.closest('.vditor-ir__node')?.classList.add('vditor-ir__node--expand')
  const r = document.createRange()
  // 优先选中占位文本节点本身（元素级边界选区在锁定/解锁切换后的 Chrome 里
  // 可能出现「打字不替换选区而是插到开头」的怪癖，文本节点选区更稳）
  const first = pick.firstChild
  if (first && first.nodeType === Node.TEXT_NODE) {
    r.setStart(first, 0)
    r.setEnd(first, (first.nodeValue || '').length)
  } else {
    r.selectNodeContents(pick)
  }
  const s = window.getSelection()!
  s.removeAllRanges()
  s.addRange(r)
  return true
}

function wrapInline(vd: Vditor, marker: string, placeholder: string): void {
  const el = editorEl(vd)
  const r = currentRange(el)
  if (!r) return
  const sel = r.toString()
  const body = sel || placeholder
  const html = escHTMLText(marker) + WBR + escHTMLText(body) + WBR + escHTMLText(marker)
  if (!insertInline(el, html)) return
  selectBetweenWbrs(el)
}

/* ---------------- 无选中时按整行生效的行内格式 ---------------- */

type InlineKind = 'bold' | 'italic' | 'code' | 'link'

/** 光标所在的叶子元素：P / 标题 / LI / 引用内段落 / 表格单元格 */
function caretLeaf(block: HTMLElement, node: Node): HTMLElement | null {
  let cur: HTMLElement | null = node.nodeType === 1 ? (node as HTMLElement) : node.parentElement
  while (cur && cur !== block) {
    if (
      cur.tagName === 'LI' ||
      cur.tagName === 'TD' ||
      cur.tagName === 'TH' ||
      cur.tagName === 'P' ||
      /^H[1-6]$/.test(cur.tagName)
    ) {
      return cur
    }
    cur = cur.parentElement
  }
  if (
    block.tagName === 'BLOCKQUOTE' ||
    block.tagName === 'UL' ||
    block.tagName === 'OL' ||
    block.tagName === 'TABLE'
  ) {
    return null
  }
  return block
}

function closestCell(block: HTMLElement, node: Node): HTMLElement | null {
  let cur: HTMLElement | null = node.nodeType === 1 ? (node as HTMLElement) : node.parentElement
  while (cur && cur !== block) {
    if (cur.tagName === 'TD' || cur.tagName === 'TH') return cur
    cur = cur.parentElement
  }
  return null
}

/** 叶子元素自身的可见文本（排除嵌套列表/代码块与 Vditor 标记） */
function leafText(leaf: HTMLElement): string {
  const clone = leaf.cloneNode(true) as HTMLElement
  clone.querySelectorAll('ul,ol,pre,table,.vditor-ir__marker').forEach((x) => x.remove())
  return (clone.textContent || '').replace(/\s+/g, ' ').trim()
}

/** 拆出 Markdown 行前缀（标题 / 引用 / 列表 / 任务列表标记），返回 [前缀, 正文] */
function splitLinePrefix(line: string): [string, string] {
  let i = (line.match(/^\s*/) || [''])[0].length
  while (i < line.length) {
    const m = line.slice(i).match(/^(?:#{1,6}\s+|>\s?|(?:[-*+]|\d+\.)\s+(?:\[[ xX]\]\s+)?)/)
    if (!m) break
    i += m[0].length
  }
  return [line.slice(0, i), line.slice(i)]
}

/** 只在行内代码之外做替换，避免破坏 `...` 里的内容 */
function outsideCode(s: string, fn: (chunk: string) => string): string {
  const re = /(`+)([\s\S]*?)\1/g
  let out = ''
  let last = 0
  let m: RegExpExecArray | null
  while ((m = re.exec(s))) {
    out += fn(s.slice(last, m.index)) + m[0]
    last = m.index + m[0].length
  }
  return out + fn(s.slice(last))
}

/** 粗略去掉行内 Markdown 标记，用于匹配 Markdown 行与 DOM 可见文本 */
function mdPlain(s: string): string {
  return s
    .replace(/\*\*|\*|`|~~|\[|\]\([^)]*\)/g, '')
    .replace(/\s+/g, ' ')
    .trim()
}

/** 在块的 Markdown 行里找到光标所在的那一行 */
function locateLine(block: HTMLElement, leaf: HTMLElement, lines: string[]): number | null {
  if (leaf === block) return 0
  const tag = block.tagName
  if (tag === 'UL' || tag === 'OL') {
    const lis = Array.from(block.children).filter((c) => c.tagName === 'LI')
    const i = lis.indexOf(leaf)
    // 简单列表：LI 顺序与 Markdown 行一一对应
    if (i >= 0 && lines.length === lis.length) return i
  }
  if (tag === 'BLOCKQUOTE') {
    const kids = Array.from(block.children).filter(
      (c) => c.tagName === 'P' || /^H[1-6]$/.test(c.tagName)
    )
    const i = kids.indexOf(leaf)
    if (i >= 0) {
      const nonEmpty = lines
        .map((l, k) => [l, k] as const)
        .filter(([l]) => splitLinePrefix(l)[1].trim() !== '')
      if (nonEmpty[i]) return nonEmpty[i][1]
    }
  }
  const wanted = leafText(leaf)
  if (!wanted) return null
  for (let k = 0; k < lines.length; k++) {
    if (mdPlain(splitLinePrefix(lines[k])[1]) === wanted) return k
  }
  return null
}

/** 整行加粗：已是整行粗体则取消；否则去掉行内已有粗体标记后整行包裹 */
function wrapBoldMd(content: string): string {
  const c = content.trim()
  if (c.length > 4 && c.startsWith('**') && c.endsWith('**')) {
    const inner = c.slice(2, -2)
    if (!inner.includes('**')) return inner.trim()
  }
  const body = outsideCode(content, (chunk) => chunk.replace(/\*\*/g, '')).trim()
  return '**' + (body || c) + '**'
}

/** 整行斜体：已是整行斜体则取消；否则去掉行内已有单星号斜体后包裹（粗体保留） */
function wrapItalicMd(content: string): string {
  const c = content.trim()
  if (c.startsWith('***') && c.endsWith('***') && c.length > 6) {
    return '**' + c.slice(3, -3).trim() + '**'
  }
  if (c.length > 2 && c.startsWith('*') && c.endsWith('*') && !c.startsWith('**') && !c.endsWith('**')) {
    const inner = c.slice(1, -1)
    if (!inner.replace(/\*\*/g, '').includes('*')) return inner.trim()
  }
  const body = outsideCode(content, (chunk) =>
    chunk.replace(/(?<!\*)\*(?!\*)([^*\n]+?)(?<!\*)\*(?!\*)/g, '$1')
  ).trim()
  return '*' + (body || c) + '*'
}

/** 整行行内代码：已是单个行内代码则取消；否则用比内容里最长反引号串更长的围栏包住 */
function wrapCodeMd(content: string): string {
  const c = content.trim()
  const simple = c.match(/^`([^`]+)`$/)
  if (simple) return simple[1]
  const runs = c.match(/`+/g) || []
  const fence = '`'.repeat(Math.max(0, ...runs.map((r) => r.length)) + 1)
  const pad = c.startsWith('`') || c.endsWith('`') || c.startsWith(' ') || c.endsWith(' ') ? ' ' : ''
  return fence + pad + c + pad + fence
}

/** 整行链接：已有链接先剥成文字避免嵌套，再包成 [整行](https://) */
function wrapLinkMd(content: string): string {
  const c = content.trim()
  const plain = c.replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
  return '[' + plain + '](https://)'
}

/**
 * 无选中（光标折叠）时把行内格式作用到光标所在整行。
 * 返回 false 表示当前行不可格式化（空行 / 代码块等），由调用方退回原来的占位插入。
 */
function formatInlineLine(vd: Vditor, kind: InlineKind): boolean {
  const el = editorEl(vd)
  const r = currentRange(el)
  if (!r || !r.collapsed) return false
  const block = topBlock(el, r.startContainer)
  if (!block) return false
  const tag = block.tagName
  if (tag === 'PRE' || tag === 'HR') return false

  const apply = (s: string): string => {
    switch (kind) {
      case 'bold':
        return wrapBoldMd(s)
      case 'italic':
        return wrapItalicMd(s)
      case 'code':
        return wrapCodeMd(s)
      case 'link':
        return wrapLinkMd(s)
    }
  }

  const mdLines = blockMd(vd, block).split('\n')
  let lineIdx = -1
  let newLine = ''

  if (tag === 'TABLE') {
    const cell = closestCell(block, r.startContainer)
    if (!cell || !cell.parentElement) return false
    const row = cell.parentElement
    const rows = Array.from(block.querySelectorAll('tr'))
    const rIdx = rows.indexOf(row as HTMLTableRowElement)
    const theadRows = block.querySelectorAll('thead tr').length
    const inHead = row.parentElement?.tagName === 'THEAD'
    const idx = inHead ? Math.max(0, rIdx) : 2 + (rIdx - theadRows)
    const cIdx = Array.from(row.children).indexOf(cell)
    if (idx < 0 || idx >= mdLines.length) return false
    const parts = mdLines[idx].split('|')
    const pi = cIdx + 1
    if (pi <= 0 || pi >= parts.length - 1) return false
    const content = parts[pi].trim()
    if (!content) return false
    parts[pi] = ' ' + apply(content) + WBR + ' '
    lineIdx = idx
    newLine = parts.join('|')
  } else {
    const leaf = caretLeaf(block, r.startContainer)
    if (!leaf) return false
    const idx = locateLine(block, leaf, mdLines)
    if (idx == null) return false
    const [prefix, content] = splitLinePrefix(mdLines[idx])
    if (!content.trim()) return false
    lineIdx = idx
    newLine = prefix + apply(content) + WBR
  }

  mdLines[lineIdx] = newLine
  const snap = tag === 'TABLE' ? null : snapshotCaret(el, r)
  replaceBlocks(vd, [block], mdLines.join('\n'), false)
  if (kind === 'link') {
    const s = window.getSelection()
    const live = s && s.rangeCount > 0 ? s.getRangeAt(0) : null
    const curBlock = live ? topBlock(el, live.startContainer) : null
    if (live && curBlock) selectMarker(curBlock, live, '.vditor-ir__marker--link', 'https://')
  } else if (snap) {
    restoreCaret(el, snap)
  }
  return true
}

function togglePrefix(kind: 'quote' | 'ul' | 'ol' | 'task', md: string): string {
  const lines = md.split('\n')
  // 空行 / 空文档：没有可「取消」的内容，点击列表 / 引用应该直接套上前缀
  if (!lines.some((l) => l.trim())) {
    if (kind === 'quote') return lines.map(() => '> ').join('\n')
    if (kind === 'ul') return lines.map(() => '- ').join('\n')
    if (kind === 'task') return lines.map(() => '- [ ] ').join('\n')
    return lines.map((_, i) => i + 1 + '. ').join('\n')
  }
  if (kind === 'quote') {
    const p = '> '
    const on = lines.every((l) => !l.trim() || l.startsWith(p))
    return lines
      .map((l) => (!l.trim() ? l : on ? l.slice(p.length) : p + l.replace(/^>\s?/, '')))
      .join('\n')
  }
  if (kind === 'ul') {
    const p = '- '
    const on = lines.every((l) => !l.trim() || l.startsWith(p))
    return lines
      .map((l) => (!l.trim() ? l : on ? l.slice(p.length) : p + l.replace(/^([-*+]|\d+\.)\s+(?:\[[ xX]\]\s+)?/, '')))
      .join('\n')
  }
  if (kind === 'task') {
    // 任务列表：已是任务项则去掉前缀恢复普通段落；否则把段落 / 无序 / 有序统一转成 `- [ ] `
    const re = /^([-*+]|\d+\.)\s+\[([ xX])\]\s+/
    const on = lines.every((l) => !l.trim() || re.test(l))
    if (on) return lines.map((l) => (!l.trim() ? l : l.replace(re, ''))).join('\n')
    return lines
      .map((l) =>
        !l.trim() ? l : '- [ ] ' + l.replace(/^([-*+]|\d+\.)\s+(?:\[[ xX]\]\s+)?/, '')
      )
      .join('\n')
  }
  const on = lines.every((l) => !l.trim() || /^\d+\.\s+/.test(l))
  let i = 0
  return lines
    .map((l) => {
      if (!l.trim()) return l
      if (on) return l.replace(/^\d+\.\s+/, '')
      i++
      return i + '. ' + l.replace(/^([-*+]|\d+\.)\s+(?:\[[ xX]\]\s+)?/, '')
    })
    .join('\n')
}

function toggleHead(md: string): string {
  const m = md.match(/^(#{1,6})\s+/)
  return m ? md.slice(m[0].length) : '## ' + md
}

/** 将选中块设为指定级别标题（1~5），level 为 0 表示清除标题 */
function applyHeading(vd: Vditor, level: number, rArg?: Range | null): void {
  const el = editorEl(vd)
  const r = rArg || currentRange(el)
  if (!r) return
  const snap = snapshotCaret(el, r)
  const blocks = selectedBlocks(el, r)
  const lv = Math.max(0, Math.min(5, level))
  if (hasTableBlock(blocks)) return
  if (!blocks.length) {
    // 空文档：直接生成对应级别的标题块（「正文」在空文档里无需动作）
    if (lv === 0) {
      el.focus()
      return
    }
    replaceBlocks(vd, [], '#'.repeat(lv) + ' ' + WBR, false)
    return
  }
  const md = blocks
    .map((b) => {
      const cur = blockMd(vd, b).replace(/^#{1,6}\s+/, '')
      return lv > 0 ? '#'.repeat(lv) + ' ' + cur : cur
    })
    .join('\n')
  replaceBlocks(vd, blocks, md + WBR, false)
  if (snap) restoreCaret(el, snap)
}

/* ---------------- 列表键盘交互：Tab / Shift+Tab 缩进，行首 Backspace 取消列表 ---------------- */

function closestLi(block: HTMLElement, node: Node): HTMLElement | null {
  let cur: HTMLElement | null = node.nodeType === 1 ? (node as HTMLElement) : node.parentElement
  while (cur && cur !== block) {
    if (cur.tagName === 'LI') return cur
    cur = cur.parentElement
  }
  return null
}

function isListMarkerLine(l: string): boolean {
  return /^\s*(?:[-*+]|\d+\.)\s+/.test(l)
}

/** 当前 LI 在块 Markdown 里对应的行号（按文档顺序把 LI 与列表标记行一一对应） */
function listItemLineIndex(lines: string[], block: HTMLElement, li: HTMLElement): number {
  const lis = Array.from(block.querySelectorAll('li')) as HTMLElement[]
  const idx = lis.indexOf(li)
  if (idx < 0) return -1
  const itemLines: number[] = []
  lines.forEach((l, i) => {
    if (isListMarkerLine(l)) itemLines.push(i)
  })
  if (itemLines.length === lis.length) return itemLines[idx]
  return -1
}

function restoreCaretInLi(el: HTMLElement, liIndex: number, offset: number): void {
  const li = Array.from(el.querySelectorAll('li'))[liIndex]
  if (!li) return
  placeCaretAtVisibleOffset(li, offset)
}

/** 列表项内按 Tab / Shift+Tab：整项缩进或反缩进（不要求光标一定在行首，与主流编辑器一致） */
export function handleListTab(vd: Vditor, shift: boolean): boolean {
  if (!vd || !vd.vditor || !vd.vditor.ir) return false
  const el = editorEl(vd)
  const r = currentRange(el)
  if (!r || !r.collapsed) return false
  const block = topBlock(el, r.startContainer)
  if (!block || (block.tagName !== 'UL' && block.tagName !== 'OL')) return false
  const li = closestLi(block, r.startContainer)
  if (!li) return false
  const lines = blockMd(vd, block).split('\n')
  const lineIdx = listItemLineIndex(lines, block, li)
  if (lineIdx < 0) return false
  if (!shift) {
    // 第一项没有可归属的上一项，不能缩进
    if (!li.previousElementSibling) return true
    lines[lineIdx] = '  ' + lines[lineIdx]
  } else {
    const indent = (lines[lineIdx].match(/^\s*/) || [''])[0].length
    if (indent < 2) return true
    lines[lineIdx] = lines[lineIdx].slice(2)
  }
  const liIdx = (Array.from(el.querySelectorAll('li')) as HTMLElement[]).indexOf(li)
  const offset = visibleOffset(li, r.startContainer, r.startOffset)
  commitPendingUndo(vd)
  replaceBlocks(vd, [block], lines.join('\n') + WBR, false)
  restoreCaretInLi(el, liIdx, offset)
  return true
}

/** 列表项自身文本最开头按 Backspace：嵌套项先反缩进，顶层项去掉列表标记变回普通段落 */
export function handleListBackspace(vd: Vditor): boolean {
  if (!vd || !vd.vditor || !vd.vditor.ir) return false
  const el = editorEl(vd)
  const r = currentRange(el)
  if (!r || !r.collapsed) return false
  const block = topBlock(el, r.startContainer)
  if (!block || (block.tagName !== 'UL' && block.tagName !== 'OL')) return false
  const li = closestLi(block, r.startContainer)
  if (!li) return false
  // 光标必须在该项自身内容的最开头；空列表项交给 Vditor 自己处理（退出列表）
  if (visibleOffset(li, r.startContainer, r.startOffset) !== 0) return false
  if (!leafText(li)) return false

  const lines = blockMd(vd, block).split('\n')
  const lineIdx = listItemLineIndex(lines, block, li)
  if (lineIdx < 0) return false
  const liIdx = (Array.from(el.querySelectorAll('li')) as HTMLElement[]).indexOf(li)
  const parentLi = li.parentElement?.closest('li')

  if (parentLi) {
    // 嵌套列表项：先反缩进一级
    const indent = (lines[lineIdx].match(/^\s*/) || [''])[0].length
    if (indent < 2) return false
    lines[lineIdx] = lines[lineIdx].slice(2)
    commitPendingUndo(vd)
    replaceBlocks(vd, [block], lines.join('\n') + WBR, false)
    restoreCaretInLi(el, liIdx, 0)
    return true
  }

  const oldBlocks = topBlocks(el)
  const blockIdx = oldBlocks.indexOf(block)
  const rawLine = lines[lineIdx]
  const indent = (rawLine.match(/^\s*/) || [''])[0]
  const content = rawLine
    .slice(indent.length)
    .replace(/^(?:[-*+]|\d+\.)\s+(?:\[[ xX]\]\s+)?/, '')

  // 该项下面若有缩进的子列表，取消父项时把子项提升到顶层列表
  let i = lineIdx + 1
  const children: string[] = []
  while (i < lines.length && lines[i].trim() && /^\s+/.test(lines[i])) {
    children.push(lines[i].replace(/^ {1,2}/, ''))
    i++
  }
  const before = lines.slice(0, lineIdx)
  const after = lines.slice(i)
  const beforeHas = before.some((l) => l.trim())
  const parts: string[] = []
  if (beforeHas) parts.push(before.join('\n'))
  parts.push(content)
  const tail = [...children, ...after]
  if (tail.some((l) => l.trim())) parts.push(tail.join('\n'))
  const newMd = parts.join('\n\n')

  commitPendingUndo(vd)
  replaceBlocks(vd, [block], newMd + WBR, false)
  // 光标落回这段文字的开头（原来所在位置）
  const newBlocks = topBlocks(el)
  const target = newBlocks[blockIdx + (beforeHas ? 1 : 0)]
  if (target) placeCaretAtVisibleOffset(target, 0)
  return true
}

/** 选中表格第一个表头单元格里的「列 1」占位文本，方便直接输入替换 */
function selectFirstTableHeader(el: HTMLElement): void {
  const cell = el.querySelector('table th, table td')
  if (!cell) return
  const sel = window.getSelection()
  if (!sel) return
  // replaceBlocks 渲染后残留的 <wbr> 标记会干扰光标定位，统一清掉后由这里显式选中占位文本
  el.querySelectorAll('wbr').forEach((w) => w.remove())
  const walker = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT)
  let node = walker.nextNode() as Text | null
  while (node && !(node.nodeValue || '').includes('列 1')) node = walker.nextNode() as Text | null
  const range = document.createRange()
  if (node) {
    const idx = (node.nodeValue || '').indexOf('列 1')
    range.setStart(node, idx)
    range.setEnd(node, idx + 3)
  } else {
    range.selectNodeContents(cell)
  }
  sel.removeAllRanges()
  sel.addRange(range)
}

/** 在当前光标处插入一张已上传的图片（![alt](url)），自动独占一行（拆开所在段落，前后文字保留） */
export function insertImage(vd: Vditor, url: string, alt = '图片'): boolean {
  if (!vd || !vd.vditor || !vd.vditor.ir) return false
  const el = editorEl(vd)
  let r = currentRange(el)
  if (!r) {
    el.focus()
    const range = document.createRange()
    range.selectNodeContents(el)
    range.collapse(false)
    const s = window.getSelection()
    if (!s) return false
    s.removeAllRanges()
    s.addRange(range)
    r = range
  }
  if (!r.collapsed) r.collapse(false)
  let block = topBlock(el, r.startContainer)
  if (!block) {
    const blocks = topBlocks(el)
    block = blocks[blocks.length - 1] || null
  }
  const imgMd = '![' + escHTMLText(alt) + '](' + escHTMLText(url) + ')'
  if (!block) {
    // 空文档：直接插入图片块
    el.focus()
    if (!insertInline(el, imgMd + WBR)) return false
    return true
  }
  // 表格内不放图片打断表格：把图片放到表格后面的新段落
  if (block.tagName === 'TABLE') {
    replaceBlocks(vd, [block], blockMd(vd, block) + '\n\n' + imgMd + WBR + '\n\n', false)
    return true
  }
  // 在光标处放入临时标记，取整块 Markdown 后按标记切分 → 图片独占一段
  const MARK = '@@ZFIMG_MARK@@'
  const marker = document.createTextNode(MARK)
  const saved = r.cloneRange()
  try {
    r.insertNode(marker)
  } catch {
    return false
  }
  let mdWithMark = ''
  try {
    mdWithMark = blockMd(vd, block)
  } catch {
    mdWithMark = ''
  }
  marker.remove()
  block.normalize()
  const sel = window.getSelection()
  if (sel && saved.startContainer.isConnected) {
    sel.removeAllRanges()
    sel.addRange(saved)
  }
  const idx = mdWithMark.indexOf(MARK)
  if (idx < 0) {
    replaceBlocks(vd, [block], blockMd(vd, block) + '\n\n' + imgMd + WBR + '\n\n', false)
    return true
  }
  const before = mdWithMark.slice(0, idx).replace(/\s+$/, '')
  const after = mdWithMark.slice(idx + MARK.length).replace(/^\s+/, '')
  const parts: string[] = []
  if (before.trim()) parts.push(before)
  parts.push(imgMd + WBR)
  if (after.trim()) parts.push(after)
  replaceBlocks(vd, [block], parts.join('\n\n'), false)
  return true
}

/**
 * Ctrl+D：复制光标所在行。
 * 列表 / 引用按行复制（保持缩进与标记，有序列表由 Lute 重新编号），
 * 段落 / 标题整块复制一份；复制出的内容紧跟原内容之后，光标落到新行 / 新块。
 * 表格不处理（返回 false），代码块等受保护块整块复制一份。
 */
export function duplicateLine(vd: Vditor): boolean {
  if (!vd || !vd.vditor || !vd.vditor.ir) return false
  const el = editorEl(vd)
  // 先收口此前防抖中的输入，复制才能作为独立一步撤销
  commitPendingUndo(vd)
  const r = currentRange(el)
  if (!r) return false
  const block = topBlock(el, r.startContainer)
  if (!block) return false
  const tag = block.tagName
  if (tag === 'TABLE' || tag === 'HR') return false
  const blocks = topBlocks(el)
  const blockIdx = blocks.indexOf(block)
  const md = blockMd(vd, block)

  // 列表：复制光标所在列表项
  if (tag === 'UL' || tag === 'OL') {
    const li = closestLi(block, r.startContainer)
    if (!li) return false
    const lines = md.split('\n')
    const lineIdx = listItemLineIndex(lines, block, li)
    if (lineIdx < 0) return false
    const all = Array.from(el.querySelectorAll('li')) as HTMLElement[]
    const liIdx = all.indexOf(li)
    const offset = visibleOffset(li, r.startContainer, r.startOffset)
    lines.splice(lineIdx + 1, 0, lines[lineIdx])
    replaceBlocks(vd, [block], lines.join('\n') + WBR, false)
    restoreCaretInLi(el, liIdx + 1, offset)
    return true
  }

  // 引用：复制光标所在行
  if (tag === 'BLOCKQUOTE') {
    const leaf = caretLeaf(block, r.startContainer)
    if (!leaf || leaf === block) return false
    const lines = md.split('\n')
    const lineIdx = locateLine(block, leaf, lines)
    if (lineIdx == null) return false
    const kidEls = (b: HTMLElement) =>
      Array.from(b.children).filter(
        (c) => c.tagName === 'P' || /^H[1-6]$/.test(c.tagName)
      ) as HTMLElement[]
    const kidIdx = kidEls(block).indexOf(leaf)
    const offset = visibleOffset(leaf, r.startContainer, r.startOffset)
    lines.splice(lineIdx + 1, 0, lines[lineIdx])
    replaceBlocks(vd, [block], lines.join('\n') + WBR, false)
    const nb = topBlocks(el)[blockIdx]
    const target = nb ? kidEls(nb)[kidIdx + 1] : null
    if (target) placeCaretAtVisibleOffset(target, offset)
    return true
  }

  // 代码块 / 数学块 / HTML 块 / 段落 / 标题：整块复制一份
  const snap = snapshotCaret(el, r)
  replaceBlocks(vd, [block], md + '\n\n' + md + WBR, false)
  if (r.collapsed) {
    const nb = topBlocks(el)[blockIdx + 1]
    if (nb) placeCaretAtVisibleOffset(nb, snap?.offset ?? 0)
  }
  return true
}

export function runAction(vd: Vditor, kind: MdAction, arg?: TableSize): void {
  if (!vd || !vd.vditor || !vd.vditor.ir) return
  const el = editorEl(vd)
  // 焦点在标题栏 / 标签输入等外部时，恢复最近一次编辑区光标并聚焦，而不是静默无响应
  let r = ensureRange(vd)
  if (!r) return
  // 收口此前 800ms 防抖窗口内尚未入栈的输入，保证这一次工具条操作可以单独撤销
  commitPendingUndo(vd)
  r = ensureRange(vd) || r

  // 没选中文本时，行内格式（加粗/斜体/代码/链接）对光标所在的整行生效；
  // 空行等无法整行格式化的场景由 formatInlineLine 返回 false，退回原来的占位插入
  if (r.collapsed && (kind === 'bold' || kind === 'italic' || kind === 'code' || kind === 'link')) {
    const block = topBlock(el, r.startContainer)
    if (block && (block.tagName === 'PRE' || block.tagName === 'HR')) return
    if (formatInlineLine(vd, kind)) return
  }

  switch (kind) {
    case 'bold':
      wrapInline(vd, '**', '粗体')
      return
    case 'italic':
      wrapInline(vd, '*', '斜体')
      return

    case 'head': {
      const snap = snapshotCaret(el, r)
      const blocks = selectedBlocks(el, r)
      if (hasTableBlock(blocks)) return
      const md = blocks.length
        ? blocks.map((b) => toggleHead(blockMd(vd, b))).join('\n')
        : toggleHead('')
      replaceBlocks(vd, blocks, md + WBR, false)
      if (snap) restoreCaret(el, snap)
      return
    }
    case 'h1':
      applyHeading(vd, 1, r)
      return
    case 'h2':
      applyHeading(vd, 2, r)
      return
    case 'h3':
      applyHeading(vd, 3, r)
      return
    case 'h4':
      applyHeading(vd, 4, r)
      return
    case 'h5':
      applyHeading(vd, 5, r)
      return
    case 'paragraph':
      applyHeading(vd, 0, r)
      return

    case 'quote':
    case 'ul':
    case 'ol':
    case 'task': {
      const snap = snapshotCaret(el, r)
      const blocks = selectedBlocks(el, r)
      if (hasTableBlock(blocks)) return
      const src = blocks.length ? blocks.map((b) => blockMd(vd, b)).join('\n') : ''
      const md = togglePrefix(kind, src)
      replaceBlocks(vd, blocks, md + WBR, false)
      if (snap) restoreCaret(el, snap)
      return
    }

    case 'code': {
      const blocks = selectedBlocks(el, r)
      const multi = !r.collapsed && (blocks.length > 1 || r.toString().includes('\n'))
      if (!multi) {
        wrapInline(vd, '`', 'code')
        return
      }
      if (!blocks.length) return
      const first = blocks[0]
      const last = blocks[blocks.length - 1]
      const text =
        blocks.length > 1
          ? blocks.map((b) => coveredText(b, r)).join('\n')
          : r.toString()
      // 首块选区之前 / 末块选区之后的残余文字不能丢：拆成前后两段保留
      let prefix = ''
      let suffix = ''
      if (first.contains(r.startContainer)) prefix = textBefore(first, r.startContainer, r.startOffset)
      if (last.contains(r.endContainer)) suffix = textAfter(last, r.endContainer, r.endOffset)
      let raw = ''
      if (prefix.trim()) raw += prefix + '\n\n'
      raw += '```\n' + WBR + text + WBR + '\n```'
      if (suffix.trim()) raw += '\n\n' + suffix
      replaceBlocks(vd, blocks, raw, true)
      return
    }

    case 'link': {
      const sel = r.toString().replace(/\n+/g, ' ')
      if (sel) {
        const html = '[' + escHTMLText(sel) + '](https://)' + WBR
        if (!insertInline(el, html)) return
        const s = window.getSelection()!
        const live = s.getRangeAt(0)
        const block = topBlock(el, live.startContainer)
        if (block) selectMarker(block, live, '.vditor-ir__marker--link', 'https://')
      } else {
        const html = '[' + WBR + '文字' + WBR + '](https://)'
        if (!insertInline(el, html)) return
        selectBetweenWbrs(el)
      }
      return
    }

    case 'image': {
      const sel = r.toString().replace(/\n+/g, ' ').trim()
      const alt = sel || '图片说明'
      const html = '![' + escHTMLText(alt) + '](attachments/)' + WBR
      if (!insertInline(el, html)) return
      const s = window.getSelection()!
      const live = s.getRangeAt(0)
      const block = topBlock(el, live.startContainer)
      if (block) selectMarker(block, live, '.vditor-ir__marker--link', 'attachments/')
      return
    }

    case 'table': {
      const rows = Math.min(TABLE_MAX, Math.max(1, Math.round(arg?.rows || 3)))
      const cols = Math.min(TABLE_MAX, Math.max(1, Math.round(arg?.cols || 3)))
      const row = (cells: string[]) => '| ' + cells.join(' | ') + ' |'
      const header = Array.from({ length: cols }, (_, i) => (i === 0 ? WBR + '列 1' + WBR : '列 ' + (i + 1)))
      const sep = Array.from({ length: cols }, () => '---')
      const body = Array.from({ length: Math.max(0, rows - 1) }, () => Array.from({ length: cols }, () => ' '))
      const tableMd = [row(header), row(sep), ...body.map((cells) => row(cells))].join('\n')
      const block = topBlock(el, r.startContainer)
      if (!block) {
        // 空文档：直接生成表格块
        replaceBlocks(vd, [], tableMd, false)
        selectFirstTableHeader(el)
        return
      }
      if (block.tagName === 'TABLE') {
        replaceBlocks(vd, [block], blockMd(vd, block) + '\n\n' + tableMd, false)
        selectFirstTableHeader(el)
        return
      }
      // 在光标处插入临时标记，取整块 Markdown 后按标记切分：
      // 光标在空行 → 空行变表格；光标在段中 → 拆成「前段 / 表格 / 后段」
      const MARK = '@@ZFTBL_MARK@@'
      const marker = document.createTextNode(MARK)
      try {
        r.insertNode(marker)
      } catch {
        return
      }
      let mdWithMarker = ''
      try {
        mdWithMarker = blockMd(vd, block)
      } catch {
        mdWithMarker = ''
      }
      marker.remove()
      block.normalize()
      const idx = mdWithMarker.indexOf(MARK)
      let parts: string[]
      if (idx < 0) {
        const cur = blockMd(vd, block)
        parts = cur.trim() ? [cur, tableMd] : [tableMd]
      } else {
        const before = mdWithMarker.slice(0, idx).replace(/\s+$/, '')
        const after = mdWithMarker.slice(idx + MARK.length).replace(/^\s+/, '')
        parts = []
        if (before.trim()) parts.push(before)
        parts.push(tableMd)
        if (after.trim()) parts.push(after)
      }
      replaceBlocks(vd, [block], parts.join('\n\n'), false)
      selectFirstTableHeader(el)
      return
    }
  }
}
