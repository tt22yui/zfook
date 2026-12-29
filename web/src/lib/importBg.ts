/**
 * 后台导入任务的前端状态机（模块级单例，全应用共用）。
 *
 * 需求 5「方案 B 进度环 + 呼吸箭头」的核心：
 *   上传 0→100% → 自动关闭弹窗、文件胶囊飞入按钮（fly）→ 后台导入中（bg）→ 完成（done）。
 *   完成后自动刷新目录树 + 自动展开目标目录（不再需要用户点「完成」确认）。
 *
 * 职责边界（避免循环依赖）：
 * - 本模块只维护「状态」：阶段、进度、任务号、气泡、小面板、互斥/恢复；
 * - **不 import state.ts**。完成后的目录树刷新与 Toast 由视图层（Rail.vue）监听
 *   `importBg.event` 触达，所以这里是纯状态 + api 依赖。
 */
import { reactive } from 'vue'
import { api } from '../api'
import type { ImportJob, ImportJobStatus } from '../api'

/** 刷新页面后据此恢复「后台导入中」按钮态 + 继续轮询。 */
export const JOB_KEY = 'zfook.import.job'
/** 文件胶囊飞入按钮的时长（与飞入动画保持一致）。 */
export const FLY_MS = 860
/** 后台任务轮询间隔。 */
export const POLL_MS = 900
/** 完成态（绿色 ✓）停留时长，之后按钮静默回到默认箭头。 */
export const DONE_HOLD_MS = 1900

/** 气泡停留时长 */
const BUBBLE_ENTER_MS = 2200
const BUBBLE_BG_MS = 2600
const BUBBLE_DONE_MS = 2200
/** 恢复的后台任务：气泡提示停留时长 */
const BUBBLE_RESTORE_MS = 3000

/**
 * 任务阶段：
 * - idle：空闲（按钮默认箭头）
 * - upload：正在上传（弹窗还开着，按钮保持默认外观）
 * - fly：上传完成、文件胶囊飞向按钮（已占用互斥通道，按钮仍保持默认外观）
 * - bg：后台导入中（按钮进度环 + 呼吸箭头；点按钮开小面板）
 * - done：完成（环变绿 + ✓，1.9s 后静默回 idle）
 */
export type ImportPhase = 'idle' | 'upload' | 'fly' | 'bg' | 'done'

/** 视图层需要给用户「说话」的事件：完成 / 失败 / 取消。 */
export type ImportEventKind = '' | 'done' | 'failed' | 'cancelled'

export type BubbleKind = 'none' | 'enter' | 'bg' | 'done'

export interface ImportBgState {
  phase: ImportPhase
  /** 当前任务号（空 = 没有任务） */
  jobId: string
  /** 当前任务的最新快照（后台中 / 完成 / 失败 / 取消都保留，供弹窗结果页渲染） */
  job: ImportJob | null
  /** 上传进度 0..100 */
  uploadPct: number
  /** 后台进度 0..100（按钮进度环 / 小面板进度条用） */
  pct: number
  /** 目标位置：'' 或 'root' = 根目录，非空 = 指定文件夹路径（'root/xxx'） */
  targetDir: string
  /** 本次导入的文件数 */
  fileCount: number
  /** 本次导入的文件名（小面板展示用，最多保留 8 个） */
  fileNames: string[]
  /** 后台任务小面板是否展开 */
  panelOpen: boolean
  /** 取消请求已发出、等服务端收尾 */
  cancelling: boolean
  /** 气泡文案（空 = 不显示） */
  bubble: string
  bubbleKind: BubbleKind
  /** 气泡最近一次变更时间戳（视图层据此重放过渡动画） */
  bubbleAt: number
  /** 飞入动画触发时间戳（0 = 未触发） */
  flyAt: number
  /** 飞入起点（弹窗中心的视口坐标） */
  flyFrom: { x: number; y: number } | null
  /** 抵达按钮的时间戳（按钮「弹一下 + 脉冲扩散」） */
  arriveAt: number
  /** 互斥提示时间戳（按钮脉冲提醒） */
  attnAt: number
  /** 完成时的目标目录（事件里带给视图层） */
  doneDir: string
  /** 给视图层的一次性事件（seq 递增触发） */
  event: { kind: ImportEventKind; seq: number; dir: string; msg: string }
  /** 导入弹窗是否开着（完成态要等弹窗关掉才复位，否则结果页会被清掉） */
  dialogOpen: boolean
}

export const importBg = reactive<ImportBgState>({
  phase: 'idle',
  jobId: '',
  job: null,
  uploadPct: 0,
  pct: 0,
  targetDir: '',
  fileCount: 0,
  fileNames: [],
  panelOpen: false,
  cancelling: false,
  bubble: '',
  bubbleKind: 'none',
  bubbleAt: 0,
  flyAt: 0,
  flyFrom: null,
  arriveAt: 0,
  attnAt: 0,
  doneDir: '',
  event: { kind: '', seq: 0, dir: '', msg: '' },
  dialogOpen: false,
})

/* ---------------- 定时器 / 轮询 ---------------- */

let pollTimer: number | undefined
let flyTimer: number | undefined
let holdTimer: number | undefined
let bubbleTimer: number | undefined
let inFlight = false
let missSeq = 0

function clearPoll() {
  if (pollTimer !== undefined) {
    window.clearInterval(pollTimer)
    pollTimer = undefined
  }
}

function clearFly() {
  if (flyTimer !== undefined) {
    window.clearTimeout(flyTimer)
    flyTimer = undefined
  }
}

function clearHold() {
  if (holdTimer !== undefined) {
    window.clearTimeout(holdTimer)
    holdTimer = undefined
  }
}

function clearBubbleTimer() {
  if (bubbleTimer !== undefined) {
    window.clearTimeout(bubbleTimer)
    bubbleTimer = undefined
  }
}

/* ---------------- localStorage ---------------- */

function lsGet(key: string): string {
  try {
    return localStorage.getItem(key) || ''
  } catch {
    return ''
  }
}
function lsSet(key: string, val: string) {
  try {
    localStorage.setItem(key, val)
  } catch {
    /* 隐私模式下 localStorage 可能不可用，忽略 */
  }
}
function lsRemove(key: string) {
  try {
    localStorage.removeItem(key)
  } catch {
    /* 同上 */
  }
}

/* ---------------- 纯函数工具 ---------------- */

/** 任务是否还在排队 / 处理中。 */
export function isActiveStatus(status: ImportJobStatus | ''): boolean {
  return status === 'queued' || status === 'parsing' || status === 'committing'
}

/**
 * 当前是否已占用「后台导入」互斥通道（飞行中或后台运行中）。
 * 任意入口（顶部按钮 / 命令面板 / 目录右键）在占用期间都不得开启新导入。
 */
export function isBgBusy(): boolean {
  return importBg.phase === 'fly' || importBg.phase === 'bg'
}

/** 后台阶段文案（按钮 title / 小面板 / 弹窗共用）。 */
export function phaseLabel(status: ImportJobStatus | ''): string {
  switch (status) {
    case 'queued':
      return '排队中'
    case 'parsing':
      return '解析文件'
    case 'committing':
      return '写入笔记'
    case 'done':
      return '完成'
    case 'failed':
      return '失败'
    case 'cancelled':
      return '已取消'
    default:
      return '处理中'
  }
}

/** 进度百分比；total 未知时返回 null（调用方用不确定态动画 / 阶段粗估）。 */
export function jobPct(job: ImportJob | null): number | null {
  const total = job?.progress?.total || 0
  const done = job?.progress?.done || 0
  if (total <= 0) return null
  return Math.max(0, Math.min(100, Math.round((done / total) * 100)))
}

/** 按钮进度环用：total 未知时按阶段粗估，避免进度环停在 0。 */
export function jobProgressPct(job: ImportJob | null): number {
  const pct = jobPct(job)
  if (pct !== null) return pct
  switch (job?.status) {
    case 'queued':
      return 4
    case 'parsing':
      return 30
    case 'committing':
      return 80
    case 'done':
      return 100
    default:
      return importBg.pct
  }
}

/** 后台气泡文案：「后台导入中 x/y · 点击查看」。 */
export function bgBubbleText(): string {
  const p = importBg.job?.progress
  const total = p?.total || 0
  if (total > 0) {
    // 0 篇完成时也显示「1/y」：正在处理第一个文件，比 0/y 更贴合直觉
    const idx = Math.min(total, Math.max(1, p?.done || 0))
    return `后台导入中 ${idx}/${total} · 点击查看`
  }
  return '后台导入中 · 点击查看'
}

/* ---------------- 事件 / 气泡 / 面板 ---------------- */

function emitEvent(kind: ImportEventKind, dir = '', msg = '') {
  importBg.event.kind = kind
  importBg.event.dir = dir
  importBg.event.msg = msg
  importBg.event.seq++
}

function setBubble(text: string, kind: BubbleKind, ms: number) {
  importBg.bubble = text
  importBg.bubbleKind = kind
  importBg.bubbleAt = Date.now()
  clearBubbleTimer()
  if (!text || ms <= 0) return
  bubbleTimer = window.setTimeout(() => {
    bubbleTimer = undefined
    // 「已转入后台」到点后改成「后台导入中 x/y」，让气泡多留一会儿
    if (importBg.bubbleKind === 'enter' && importBg.phase === 'bg') {
      setBubble(bgBubbleText(), 'bg', BUBBLE_BG_MS)
      return
    }
    importBg.bubble = ''
    importBg.bubbleKind = 'none'
  }, ms)
}

function hideBubble() {
  clearBubbleTimer()
  importBg.bubble = ''
  importBg.bubbleKind = 'none'
}

export function togglePanel() {
  if (importBg.panelOpen) closePanel()
  else importBg.panelOpen = true
}

export function closePanel() {
  const wasOpen = importBg.panelOpen
  importBg.panelOpen = false
  // 完成态靠面板承接「撤销本次导入」：面板收起后按钮静默回默认箭头
  if (wasOpen && importBg.phase === 'done' && !importBg.dialogOpen) finishDone()
}

/** 互斥提醒：按钮脉冲一下（由视图层按 attnAt 播放动画）。 */
export function showAttn() {
  importBg.attnAt = Date.now()
}

/** 导入弹窗开关状态（完成态要等弹窗关掉才复位）。 */
export function setDialogOpen(open: boolean) {
  importBg.dialogOpen = open
  if (open) return
  if (importBg.phase === 'done') {
    finishDone()
    return
  }
  // 失败 / 取消留下的终态结果：弹窗关掉就作废，下次打开回到第 1 步
  const j = importBg.job
  if (importBg.phase === 'idle' && j && !isActiveStatus(j.status)) resetImportBg()
}

/* ---------------- 上传阶段 ---------------- */

/** 开始上传：进入 upload 阶段（按钮保持默认外观，弹窗照常显示上传进度）。 */
export function beginUpload(fileCount: number, targetDir: string, fileNames: string[]) {
  clearPoll()
  clearFly()
  clearHold()
  hideBubble()
  importBg.phase = 'upload'
  importBg.uploadPct = 0
  importBg.pct = 0
  importBg.jobId = ''
  importBg.job = null
  importBg.fileCount = fileCount
  importBg.fileNames = fileNames.slice(0, 8)
  importBg.targetDir = targetDir ?? ''
  importBg.panelOpen = false
  importBg.cancelling = false
  importBg.flyAt = 0
  importBg.flyFrom = null
}

/** 上传进度 0..100。 */
export function setUploadPct(pct: number) {
  importBg.uploadPct = Math.max(0, Math.min(100, Math.round(pct)))
}

/** 上传失败 / 被拒（例如服务端 409 互斥）：回到空闲。 */
export function abortUpload() {
  if (importBg.phase !== 'upload') return
  importBg.phase = 'idle'
  importBg.uploadPct = 0
}

/* ---------------- 飞行 → 后台 ---------------- */

export interface StartBackgroundInput {
  jobId: string
  targetDir: string
  fileCount: number
  fileNames: string[]
  /** 飞入起点（弹窗中心的视口坐标） */
  from: { x: number; y: number }
}

/**
 * 上传完成：自动转入后台（不再需要用户点「后台运行」）。
 * 先进入 fly 阶段占住互斥通道，FLY_MS 后自动进入 bg 并开始轮询。
 */
export function startBackground(input: StartBackgroundInput) {
  clearPoll()
  clearFly()
  clearHold()
  hideBubble()
  importBg.jobId = input.jobId
  importBg.job = null
  importBg.targetDir = input.targetDir ?? ''
  importBg.fileCount = input.fileCount
  importBg.fileNames = input.fileNames.slice(0, 8)
  importBg.uploadPct = 100
  importBg.pct = 0
  importBg.panelOpen = false
  importBg.cancelling = false
  importBg.phase = 'fly'
  importBg.flyFrom = input.from
  importBg.flyAt = Date.now()
  // 记下任务号：刷新页面后据此恢复后台态（不要覆盖已有任务的 id：同一时间只允许一个任务）
  lsSet(JOB_KEY, input.jobId)
  flyTimer = window.setTimeout(() => {
    flyTimer = undefined
    enterBg()
  }, FLY_MS)
}

/** 飞入动画结束、正式进入后台态：按钮弹一下 + 气泡提示 + 开始轮询。 */
function enterBg() {
  if (importBg.phase !== 'fly') return
  importBg.phase = 'bg'
  importBg.arriveAt = Date.now()
  setBubble('已转入后台，在这里查看', 'enter', BUBBLE_ENTER_MS)
  startPolling()
  void pollNow()
}

/** 把后台任务状态写进 store（弹窗结果页、小面板、按钮都读它）。 */
function applyJob(j: ImportJob) {
  importBg.job = j
  importBg.jobId = j.id
  importBg.targetDir = j.options?.targetDir ?? importBg.targetDir ?? ''
  importBg.pct = jobProgressPct(j)
  if (isActiveStatus(j.status)) {
    if (importBg.phase !== 'bg') {
      importBg.phase = 'bg'
      importBg.arriveAt = Date.now()
    }
    if (importBg.bubbleKind === 'bg') importBg.bubble = bgBubbleText()
    return
  }
  settle(j)
}

/** 终态收尾：完成 → 停在 done（等视图层刷新目录）；失败 / 取消 → 直接回 idle。 */
function settle(j: ImportJob) {
  clearPoll()
  lsRemove(JOB_KEY)
  const dir = (j.options?.targetDir ?? importBg.targetDir ?? '').trim()
  if (j.status === 'done') {
    importBg.pct = 100
    importBg.phase = 'done'
    importBg.doneDir = dir
    importBg.cancelling = false
    importBg.panelOpen = false
    setBubble('导入完成 · 目录已自动刷新', 'done', BUBBLE_DONE_MS)
    // 目录树自动刷新 + 自动展开目标目录由 Rail.vue 监听事件执行
    emitEvent('done', dir)
    clearHold()
    holdTimer = window.setTimeout(() => {
      holdTimer = undefined
      if (importBg.phase !== 'done') return
      // 弹窗 / 完成态小面板还开着：等它关掉再复位，否则撤销入口会被清掉
      if (importBg.dialogOpen || importBg.panelOpen) return
      finishDone()
    }, DONE_HOLD_MS)
    return
  }
  const kind: ImportEventKind = j.status === 'cancelled' ? 'cancelled' : 'failed'
  importBg.phase = 'idle'
  importBg.cancelling = false
  importBg.panelOpen = false
  hideBubble()
  emitEvent(kind, dir, j.error || '')
}

/** done 态复位：回到空闲（按钮静默回默认箭头）。 */
function finishDone() {
  clearHold()
  importBg.phase = 'idle'
  importBg.jobId = ''
  importBg.job = null
  importBg.pct = 0
  importBg.uploadPct = 0
  importBg.panelOpen = false
  importBg.cancelling = false
  hideBubble()
  lsRemove(JOB_KEY)
}

/** 彻底复位（清掉任务记录，回到空闲；不动 dialogOpen）。 */
export function resetImportBg() {
  clearPoll()
  clearFly()
  clearHold()
  hideBubble()
  importBg.phase = 'idle'
  importBg.jobId = ''
  importBg.job = null
  importBg.uploadPct = 0
  importBg.pct = 0
  importBg.panelOpen = false
  importBg.cancelling = false
  importBg.flyAt = 0
  importBg.flyFrom = null
  importBg.fileCount = 0
  importBg.fileNames = []
  lsRemove(JOB_KEY)
}

/* ---------------- 轮询 ---------------- */

function startPolling() {
  clearPoll()
  missSeq = 0
  pollTimer = window.setInterval(() => {
    void pollNow()
  }, POLL_MS)
}

async function pollNow() {
  const id = importBg.jobId
  if (!id || inFlight) return
  inFlight = true
  try {
    const j = await api.importGetJob(id)
    if (id !== importBg.jobId) return // 轮询期间换过任务
    missSeq = 0
    applyJob(j)
  } catch (e: any) {
    // 服务端读写 job.json 撞车（Windows 共享冲突）也可能回一次 404，连续确认两次才判定过期
    if (e?.status === 404) {
      missSeq++
      if (missSeq >= 2) {
        clearPoll()
        lsRemove(JOB_KEY)
        const dir = importBg.targetDir
        finishDone()
        emitEvent('failed', dir, '导入任务已过期，请重新导入')
      }
    }
    // 其它错误（503 / 网络抖动）保持现状，下一轮继续拉
  } finally {
    inFlight = false
  }
}

/* ---------------- 取消任务 ---------------- */

/** 撤销本次导入（完成态小面板的「撤销本次导入」）：把新建的笔记整体移入回收站并复位按钮。 */
export async function undoBgJob(): Promise<{ trashed: number; ids: string[] }> {
  const id = importBg.jobId
  if (!id) throw new Error('没有可撤销的导入任务')
  const r = await api.importUndoJob(id)
  if (importBg.job) importBg.job.undone = true
  finishDone()
  return r
}

/** 取消后台任务（小面板 / 弹窗的「取消任务」）。终态由轮询收尾。 */
export async function cancelBg(): Promise<void> {
  const id = importBg.jobId
  if (!id || importBg.cancelling) return
  importBg.cancelling = true
  try {
    const j = await api.importCancelJob(id)
    if (id !== importBg.jobId) return
    importBg.job = j
    if (isActiveStatus(j.status)) {
      // 还没真正停下：保持 cancelling（按钮 / 面板显示「取消中…」），等轮询拿到终态
      if (importBg.phase !== 'bg') {
        importBg.phase = 'bg'
        startPolling()
      }
      return
    }
    settle(j)
  } catch (e: any) {
    importBg.cancelling = false
    if (e?.status === 404) {
      clearPoll()
      const dir = importBg.targetDir
      finishDone()
      emitEvent('failed', dir, '导入任务不存在或已过期')
    }
    // 其它失败保持现状：下一轮轮询继续，用户可再点一次
  }
}

/* ---------------- 页面加载恢复 ---------------- */

/**
 * 打开页面时恢复后台任务：先看 localStorage 里记的任务号，再看服务端有没有活跃任务。
 * 有活跃任务则直接恢复按钮后台态并继续轮询（不弹窗卡住）。
 */
export async function restoreImportBackground(): Promise<void> {
  if (importBg.phase !== 'idle' || importBg.jobId) return
  let job: ImportJob | null = null
  const saved = lsGet(JOB_KEY)
  if (saved) {
    try {
      job = await api.importGetJob(saved)
    } catch (e: any) {
      if (e?.status === 404) lsRemove(JOB_KEY)
    }
  }
  if (importBg.phase !== 'idle' || importBg.jobId) return // 等待期间已经开始新任务了
  if (!job) {
    try {
      const list = await api.importActiveJobs()
      const first = list[0]
      if (first?.id) {
        try {
          job = await api.importGetJob(first.id)
        } catch {
          job = null
        }
      }
    } catch {
      /* 拉不到就按没有任务处理 */
    }
  }
  if (importBg.phase !== 'idle' || importBg.jobId) return
  if (!job) return
  if (!isActiveStatus(job.status)) {
    // 上次的任务已经结束：清掉记录（结果不再跟随）
    lsRemove(JOB_KEY)
    return
  }
  lsSet(JOB_KEY, job.id)
  importBg.jobId = job.id
  importBg.job = job
  importBg.targetDir = job.options?.targetDir ?? ''
  importBg.fileCount = job.progress?.total || 0
  importBg.pct = jobProgressPct(job)
  importBg.phase = 'bg'
  importBg.arriveAt = Date.now()
  setBubble(bgBubbleText(), 'bg', BUBBLE_RESTORE_MS)
  startPolling()
  void pollNow()
}
