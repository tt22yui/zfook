import { reactive } from 'vue'

export type DragKind = 'note' | 'dir'

/**
 * 位移阈值（px）：mousedown 后指针移动不足这个距离就触发的 dragstart 视为程序化极小位移，直接取消。
 * 说明：Chromium 原生 HTML5 dragstart 在指针移动约 4px 时就已触发（Firefox/Safari 可能更小），
 * 阈值不能大于浏览器自己的起步阈值，否则真实拖拽会被误取消。这里只取 2px 拦程序化/极小的位移；
 * **真正防「拖完补发 click 误展开」靠的是 dragend / drop 之后 300ms 的 click 抑制窗口**（suppressRowClick）。
 */
export const DRAG_THRESHOLD = 2
/** 拖拽结束（dragend / drop）后抑制行 click 的时间窗口（ms），避免浏览器补发的 click 误展开目录 */
export const CLICK_SUPPRESS_MS = 300

/** 目录树拖拽的共享状态（递归的 NoteTree 实例共用一份） */
export const drag = reactive({
  kind: null as DragKind | null,
  /** 被拖动项：笔记 id 或目录完整路径 */
  id: '',
  /** 原容器：笔记原目录 / 目录原父目录 */
  from: '',
  /** 在原列表里的下标（用于计算移除后的插入下标） */
  index: -1,
  active: false,
  /** 本次拖拽是否已越过位移阈值，真正进入拖动 */
  moved: false,
  /** 在这个时间戳（epoch ms）之前，目录行 / caret 的 click 一律忽略 */
  suppressClickUntil: 0,
  /** 当前高亮的行 key：'n:<id>' 或 'd:<path>' */
  overKey: '',
  overPos: '' as '' | 'before' | 'after' | 'into',
  /** 目标位置：目标目录（目录拖动时是其新父目录）与插入下标（未按移除调整） */
  target: null as null | { dir: string; index: number },
})

export function resetDrag() {
  drag.kind = null
  drag.id = ''
  drag.from = ''
  drag.index = -1
  drag.active = false
  drag.moved = false
  drag.overKey = ''
  drag.overPos = ''
  drag.target = null
}

/* ---------------- 指针位移跟踪（用于 dragstart 的阈值判断） ---------------- */

let downPoint: { x: number; y: number } | null = null
let lastPoint: { x: number; y: number } | null = null

/** 行 mousedown 时记录起点（后续 dragstart 据此判断是否真的移动了） */
export function notePointerDown(x: number, y: number) {
  downPoint = { x, y }
  lastPoint = { x, y }
}

/** 清掉起点记录（mouseup 或拖拽取消时） */
export function clearPointerDown() {
  downPoint = null
  lastPoint = null
}

/**
 * 指针是否已越过阈值。
 * 没有 mousedown 记录（程序合成的 DragEvent，如 e2e 的 synthDrag）时返回 true，
 * 不做限制，保证合成拖拽与 Playwright 拖拽都能正常触发。
 */
export function pointerMovedBeyondThreshold(e?: { clientX: number; clientY: number }): boolean {
  if (!downPoint) return true
  const base = downPoint
  let best = 0
  if (lastPoint) best = Math.max(best, Math.hypot(lastPoint.x - base.x, lastPoint.y - base.y))
  if (e && (e.clientX || e.clientY)) {
    best = Math.max(best, Math.hypot(e.clientX - base.x, e.clientY - base.y))
  }
  return best >= DRAG_THRESHOLD
}

/** 拖拽结束后的一小段时间内抑制行 click（防误展开 / 误选中） */
export function suppressRowClick(ms = CLICK_SUPPRESS_MS) {
  drag.suppressClickUntil = Date.now() + ms
}

/** 当前是否处于「拖拽刚结束」的 click 抑制窗口 */
export function isRowClickSuppressed(): boolean {
  return Date.now() < drag.suppressClickUntil
}

if (typeof window !== 'undefined') {
  window.addEventListener(
    'mousemove',
    (e) => {
      if (downPoint) lastPoint = { x: e.clientX, y: e.clientY }
    },
    true
  )
  window.addEventListener(
    'mouseup',
    () => {
      clearPointerDown()
    },
    true
  )
}
