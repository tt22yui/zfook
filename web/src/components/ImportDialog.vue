<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { api } from '../api'
import type { ImportJob, ImportJobStatus } from '../api'
import {
  allDirPaths,
  clearCurrentNote,
  closeImport,
  expandPath,
  openNote,
  persistPrefs,
  refreshTrash,
  refreshTree,
  state,
  toast,
} from '../state'

type Picked = { path: string; file: File }

/** 当前任务的 id 存在这里：关掉弹窗 / 刷新页面后回来还能接着看进度与结果。 */
const JOB_KEY = 'zfook.import.job'
/** 轮询间隔：太频繁没必要，太慢进度条会卡顿。 */
const POLL_MS = 900
/** 结果列表最多渲染多少行（几千篇时 DOM 会拖死浏览器）。 */
const MAX_ROWS = 200

const step = ref<1 | 2 | 3>(1)
/** uploading 只表示「正在上传」：处理中允许关闭弹窗，任务在后台继续。 */
const uploading = ref(false)
const uploadPct = ref(0)
const cancelBusy = ref(false)
const errMsg = ref('')
const picked = ref<Picked[]>([])
const assets = ref<Picked[]>([])
const ignoredLocal = ref(0)
const dragOver = ref(false)

const targetDir = ref('inbox')
const conflict = ref<'rename' | 'skip'>('rename')
const keepDirs = ref(true)
const keepMtime = ref(true)

const jobId = ref('')
const job = ref<ImportJob | null>(null)
const undoBusy = ref(false)
const undone = ref(false)

const fileInput = ref<HTMLInputElement | null>(null)
const folderInput = ref<HTMLInputElement | null>(null)

const NOTE_EXT = new Set(['md', 'markdown', 'txt', 'one', 'onepkg'])
const IMG_EXT = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp'])

let pollTimer: number | undefined

/* ---------------- 基础工具 ---------------- */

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

function extOf(name: string): string {
  const i = name.lastIndexOf('.')
  return i >= 0 ? name.slice(i + 1).toLowerCase() : ''
}

function isActiveStatus(status: ImportJobStatus): boolean {
  return status === 'queued' || status === 'parsing' || status === 'committing'
}

/** 后端在排队/处理中的任务状态文案。 */
const phaseText = computed(() => {
  const j = job.value
  if (!j) return uploading.value ? '正在上传…' : '正在处理…'
  switch (j.status) {
    case 'queued':
      return '排队中'
    case 'parsing':
      return '正在解析笔记内容'
    case 'committing':
      return '正在写入笔记'
    case 'cancelled':
      return '任务已取消'
    case 'failed':
      return '处理失败'
    default:
      return '已完成'
  }
})

/** 进度百分比；total 未知时返回 null（进度条用不确定态动画）。 */
const progressPct = computed<number | null>(() => {
  const total = job.value?.progress?.total || 0
  const done = job.value?.progress?.done || 0
  if (total <= 0) return null
  return Math.max(0, Math.min(100, Math.round((done / total) * 100)))
})

const progressDetail = computed(() => {
  const p = job.value?.progress
  if (!p || !p.total) return ''
  return `${p.done} / ${p.total}`
})

const visibleResults = computed(() => {
  const rows = job.value?.results || []
  return rows.slice(0, MAX_ROWS)
})

const hiddenResults = computed(() => Math.max(0, (job.value?.results?.length || 0) - visibleResults.value.length))

const createdCount = computed(() => (job.value?.results || []).filter((r) => r.status === 'created' && r.id).length)

/* ---------------- 第 1 步：选文件 + 选项 ---------------- */

const dirOptions = computed(() => {
  const list = allDirPaths(state.roots)
  if (!list.includes('inbox')) list.unshift('inbox')
  if (targetDir.value && !list.includes(targetDir.value)) list.push(targetDir.value)
  return list
})

const stepSub = computed(() => `第 ${step.value} 步 / 共 3 步`)

const counts = computed(() => {
  const c = { one: 0, md: 0, txt: 0 }
  for (const p of picked.value) {
    const e = extOf(p.path)
    if (e === 'one' || e === 'onepkg') c.one++
    else if (e === 'md' || e === 'markdown') c.md++
    else if (e === 'txt') c.txt++
  }
  return c
})

function normPath(p: string): string {
  p = p.replace(/\\/g, '/').trim()
  while (p.startsWith('./')) p = p.slice(2)
  p = p.replace(/^\/+/, '')
  return p.split('/').filter((s) => s && s !== '.').join('/')
}

function isIgnoredPath(path: string): boolean {
  return path.split('/').some((seg) => seg.startsWith('.') || seg === '__MACOSX')
}

function addEntries(entries: { file: File; path: string }[]) {
  const pickedByPath = new Map(picked.value.map((p) => [p.path, p]))
  const assetsByPath = new Map(assets.value.map((p) => [p.path, p]))
  for (const e of entries) {
    const path = normPath(e.path || e.file.name)
    if (!path || isIgnoredPath(path)) {
      ignoredLocal.value++
      continue
    }
    const ext = extOf(path)
    if (NOTE_EXT.has(ext)) {
      pickedByPath.set(path, { path, file: e.file })
    } else if (IMG_EXT.has(ext)) {
      assetsByPath.set(path, { path, file: e.file })
    } else {
      ignoredLocal.value++
    }
  }
  picked.value = Array.from(pickedByPath.values()).sort((a, b) => a.path.localeCompare(b.path))
  assets.value = Array.from(assetsByPath.values())
}

function onPick(e: Event) {
  const input = e.target as HTMLInputElement
  const files = Array.from(input.files || [])
  addEntries(
    files.map((f) => ({
      file: f,
      path: (f as any).webkitRelativePath || f.name,
    }))
  )
  input.value = ''
}

function openFilePicker() {
  if (uploading.value) return
  fileInput.value?.click()
}

function openFolderPicker() {
  if (uploading.value) return
  folderInput.value?.click()
}

function removePicked(path: string) {
  picked.value = picked.value.filter((p) => p.path !== path)
}

function clearPicked() {
  picked.value = []
  assets.value = []
  ignoredLocal.value = 0
}

async function onDrop(e: DragEvent) {
  dragOver.value = false
  if (uploading.value) return
  const dt = e.dataTransfer
  if (!dt) return
  const out: { file: File; path: string }[] = []
  const items = dt.items ? Array.from(dt.items) : []
  const roots: any[] = []
  for (const it of items) {
    const entry = (it as any).webkitGetAsEntry?.()
    if (entry) roots.push(entry)
  }
  if (roots.length) {
    const walk = async (entry: any, prefix: string): Promise<void> => {
      if (entry.isFile) {
        const file: File = await new Promise((res, rej) => entry.file(res, rej))
        out.push({ file, path: prefix ? prefix + '/' + entry.name : entry.name })
        return
      }
      if (entry.isDirectory) {
        const reader = entry.createReader()
        const base = prefix ? prefix + '/' + entry.name : entry.name
        for (;;) {
          const batch: any[] = await new Promise((res, rej) => reader.readEntries(res, rej))
          if (!batch.length) break
          for (const child of batch) await walk(child, base)
        }
      }
    }
    for (const r of roots) {
      try {
        await walk(r, '')
      } catch {
        /* 某些条目读不了就跳过 */
      }
    }
    addEntries(out)
    return
  }
  // 退化：只拿到扁平文件列表（拖拽普通文件时）
  if (dt.files?.length) {
    addEntries(Array.from(dt.files).map((f) => ({ file: f, path: f.name })))
  }
}

function fmtSize(n: number): string {
  if (n < 1024) return n + ' B'
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB'
  return (n / 1024 / 1024).toFixed(1) + ' MB'
}

/* ---------------- 任务轮询 ---------------- */

function stopPolling() {
  if (pollTimer !== undefined) {
    clearInterval(pollTimer)
    pollTimer = undefined
  }
}

function startPolling() {
  stopPolling()
  pollTimer = window.setInterval(() => void pollOnce(), POLL_MS)
}

async function refreshAfterImport() {
  // 导入完成后目标目录若处于折叠态，新笔记在树里看不到：先展开目标目录（含所有祖先）再刷新
  const dir = (job.value?.options?.targetDir || targetDir.value || state.importDir || 'inbox').trim() || 'inbox'
  expandPath(dir)
  persistPrefs()
  await Promise.all([
    refreshTree().catch(() => {}),
    refreshTrash().catch(() => {}),
  ])
}

/** 进入终态（完成/失败/取消）后统一走这里：停轮询、进第 3 步、刷新目录树。 */
function settle(j: ImportJob) {
  job.value = j
  undone.value = j.undone
  if (!isActiveStatus(j.status)) {
    stopPolling()
    step.value = 3
    void refreshAfterImport()
  }
}

/** 连续 404 计数：只有连续确认两次才判定任务已过期，单次抖动的 404 不丢任务。 */
let missSeq = 0

/** 任务确实没了（超过保留期被清理）：清记录回到第 1 步。 */
function markExpired() {
  stopPolling()
  lsRemove(JOB_KEY)
  job.value = null
  jobId.value = ''
  missSeq = 0
  step.value = 1
  errMsg.value = '导入任务已过期，请重新选择文件'
}

async function pollOnce() {
  const id = jobId.value
  if (!id) return
  try {
    const j = await api.importGetJob(id)
    if (jobId.value !== id) return // 轮询期间重置过
    missSeq = 0
    settle(j)
  } catch (e: any) {
    if (e?.status === 404) {
      // 服务端读写 job.json 撞车（Windows 共享冲突）也可能回一次 404，先再确认一次；
      // 读取失败（503）与网络抖动都保持现状，下一轮继续拉。
      missSeq++
      if (missSeq >= 2) markExpired()
    }
  }
}

/** 拉任务状态：404 隔一会儿再确认一次，避免把瞬时失败当「任务不存在」。 */
async function fetchJob(id: string): Promise<ImportJob | null> {
  for (let i = 0; i < 2; i++) {
    try {
      return await api.importGetJob(id)
    } catch (e: any) {
      if (e?.status !== 404 || i === 1) throw e
      await new Promise((r) => setTimeout(r, 300))
    }
  }
  return null
}

/** 打开弹窗时恢复上次的任务：先看 localStorage，再看服务端有没有跑着的任务。 */
async function restore() {
  missSeq = 0
  const saved = lsGet(JOB_KEY)
  if (saved) {
    try {
      const j = await fetchJob(saved)
      if (j) {
        jobId.value = j.id
        job.value = j
        undone.value = j.undone
        if (isActiveStatus(j.status)) {
          step.value = 2
          startPolling()
        } else {
          step.value = 3
          // 关着弹窗期间任务已经跑完：重新打开时补一次目录树刷新（并展开目标目录）
          void refreshAfterImport()
        }
        return
      }
    } catch (e: any) {
      if (e?.status === 404) lsRemove(JOB_KEY)
    }
  }
  try {
    const jobs = await api.importActiveJobs()
    const first = jobs[0]
    if (first?.id) {
      const j = await fetchJob(first.id)
      if (j) {
        lsSet(JOB_KEY, j.id)
        jobId.value = j.id
        job.value = j
        step.value = 2
        startPolling()
        return
      }
    }
  } catch {
    /* 拉不到就按没有任务处理 */
  }
  step.value = 1
}

/* ---------------- 主要动作 ---------------- */

function resetAll() {
  stopPolling()
  missSeq = 0
  step.value = 1
  uploading.value = false
  uploadPct.value = 0
  cancelBusy.value = false
  errMsg.value = ''
  picked.value = []
  assets.value = []
  ignoredLocal.value = 0
  dragOver.value = false
  conflict.value = 'rename'
  keepDirs.value = true
  keepMtime.value = true
  job.value = null
  jobId.value = ''
  undoBusy.value = false
  undone.value = false
}

watch(
  () => state.importOpen,
  (open) => {
    if (open) {
      resetAll()
      targetDir.value = state.importDir || 'inbox'
      void restore()
    } else {
      // 关弹窗只是停止轮询，任务继续跑；记录留着下次回来接着看
      stopPolling()
    }
  }
)

onBeforeUnmount(stopPolling)

function tryClose() {
  if (uploading.value) return // 上传进行中先不让关，避免半截上传
  closeImport()
}

function onBackdrop(e: MouseEvent) {
  if (e.target === e.currentTarget) tryClose()
}

/** 上传文件并创建后台任务（成功后进入第 2 步开始轮询）。 */
async function startImport() {
  if (uploading.value || !picked.value.length) return
  uploading.value = true
  uploadPct.value = 0
  errMsg.value = ''
  try {
    const payload = [...picked.value, ...assets.value].map((p) => ({ path: p.path, file: p.file }))
    const resp = await api.importCreateJob(
      payload,
      {
        targetDir: targetDir.value || 'inbox',
        conflict: conflict.value,
        keepDirs: keepDirs.value,
        keepMtime: keepMtime.value,
      },
      (p) => {
        uploadPct.value = p
      }
    )
    jobId.value = resp.id
    lsSet(JOB_KEY, resp.id)
    job.value = null
    step.value = 2
    await pollOnce()
    if (jobId.value === resp.id && step.value === 2) startPolling()
  } catch (e: any) {
    errMsg.value = e?.message || String(e)
  } finally {
    uploading.value = false
  }
}

/** 后台运行：关掉弹窗，任务在服务端继续（不清 localStorage）。 */
function runInBackground() {
  closeImport()
}

async function cancelTask() {
  const id = jobId.value
  if (!id || cancelBusy.value) return
  cancelBusy.value = true
  errMsg.value = ''
  try {
    const j = await api.importCancelJob(id)
    settle(j)
    if (isActiveStatus(j.status) && step.value === 2) startPolling()
  } catch (e: any) {
    if (e?.status === 404) {
      markExpired()
    } else {
      errMsg.value = e?.message || String(e)
    }
  } finally {
    cancelBusy.value = false
  }
}

async function undoImport() {
  const j = job.value
  if (!j || undoBusy.value || undone.value) return
  undoBusy.value = true
  try {
    const r = await api.importUndoJob(j.id)
    undone.value = true
    if (job.value) job.value.undone = true
    // 当前打开（或被选中）的笔记也在被撤销的批次里：清空编辑区，别让已删笔记还挂在界面上
    const currentId = state.note?.id || ''
    if (currentId && (r.ids || []).includes(currentId)) clearCurrentNote()
    await refreshAfterImport()
    toast(`已撤销本次导入，${r.trashed} 篇笔记已移入回收站`)
  } catch (e: any) {
    toast('撤销失败：' + (e?.message || e))
  } finally {
    undoBusy.value = false
  }
}

/** 再导入一批：清空结果回到第 1 步（目标目录选择保留）。 */
function againImport() {
  lsRemove(JOB_KEY)
  resetAll()
}

/** 完成：关闭弹窗并清掉本地记录（服务端 job.json 保留 24 小时，可在任务记录里被清理）。 */
function finishImport() {
  stopPolling()
  lsRemove(JOB_KEY)
  closeImport()
}

async function openResult(id?: string) {
  if (!id) return
  closeImport()
  try {
    await openNote(id)
  } catch (e: any) {
    toast('打开失败：' + (e?.message || e))
  }
}
</script>

<template>
  <div
    class="overlay"
    id="importOverlay"
    :class="{ open: state.importOpen }"
    role="dialog"
    aria-modal="true"
    aria-label="导入笔记"
    @mousedown="onBackdrop"
  >
    <div class="sheet import-dlg" id="importDlg">
      <div class="imp-head">
        <svg class="i"><use href="#i-import"></use></svg>
        <span class="imp-title">导入笔记</span>
        <span class="imp-sub">{{ stepSub }}</span>
        <button class="imp-x" type="button" aria-label="关闭" :disabled="uploading" @click="tryClose">
          <svg class="i"><use href="#i-x"></use></svg>
        </button>
      </div>

      <div class="imp-steps" aria-hidden="true">
        <span class="imp-st" :class="{ on: step === 1, done: step > 1 }"><span class="n">1</span>选择</span>
        <span class="ln"></span>
        <span class="imp-st" :class="{ on: step === 2, done: step > 2 }"><span class="n">2</span>处理</span>
        <span class="ln"></span>
        <span class="imp-st" :class="{ on: step === 3 }"><span class="n">3</span>完成</span>
      </div>

      <div
        class="imp-body"
        :class="{ 'is-drag': dragOver }"
        @dragover.prevent="dragOver = true"
        @dragleave.prevent="dragOver = false"
        @drop.prevent="onDrop"
      >
        <!-- ============ 第 1 步：选择来源与选项 ============ -->
        <template v-if="step === 1">
          <button type="button" class="imp-pick" id="impPick" @click="openFilePicker">
            <span class="imp-pick-ico">
              <svg class="i"><use href="#i-import"></use></svg>
            </span>
            <span class="imp-pick-main">
              <span class="imp-pick-t">点击选择文件，或把文件 / 文件夹拖到这里</span>
              <span class="imp-pick-s">按扩展名<b>自动识别格式并匹配解析方式</b>：OneNote <b>.one / .onepkg</b> · Markdown <b>.md / .markdown</b> · TXT <b>.txt</b></span>
            </span>
          </button>
          <div class="imp-pick-actions">
            <button type="button" class="imp-link" id="impFileBtn" @click="openFilePicker">
              <svg class="i"><use href="#i-file"></use></svg>选择文件
            </button>
            <span class="imp-sep">·</span>
            <button type="button" class="imp-link" id="impFolderBtn" @click="openFolderPicker">
              <svg class="i"><use href="#i-folder"></use></svg>选择文件夹（保留目录结构）
            </button>
            <span class="grow"></span>
            <span class="imp-pick-tip">多种格式可一次混选，支持整文件夹拖入</span>
          </div>

          <input
            ref="fileInput"
            data-imp-file
            type="file"
            accept=".one,.onepkg,.md,.markdown,.txt,.png,.jpg,.jpeg,.gif,.webp"
            multiple
            hidden
            @change="onPick"
          />
          <input ref="folderInput" type="file" webkitdirectory multiple hidden @change="onPick" />

          <template v-if="picked.length || assets.length || ignoredLocal">
            <div class="imp-detected" v-if="picked.length">
              <span class="imp-det-label">自动识别</span>
              <span v-if="counts.one" class="imp-chip one" data-fmt="one">1N OneNote 解析 · {{ counts.one }} 个</span>
              <span v-if="counts.md" class="imp-chip md" data-fmt="md">MD Markdown 解析 · {{ counts.md }} 个</span>
              <span v-if="counts.txt" class="imp-chip txt" data-fmt="txt">TXT 文本解析 · {{ counts.txt }} 个</span>
              <span v-if="assets.length" class="imp-chip img">图片素材 · {{ assets.length }} 张</span>
            </div>
            <div class="imp-picked-head">
              <span v-if="picked.length">已选 {{ picked.length }} 个文件<span v-if="assets.length"> · 含 {{ assets.length }} 张图片素材</span><span v-if="ignoredLocal"> · 忽略 {{ ignoredLocal }} 个不支持的文件</span></span>
              <span v-else-if="assets.length">只选了 {{ assets.length }} 张图片素材（还需要选择笔记文件）</span>
              <span v-else>忽略 {{ ignoredLocal }} 个不支持的文件</span>
              <span class="grow"></span>
              <button v-if="picked.length || assets.length" type="button" class="imp-link" @click="clearPicked">清空</button>
            </div>
            <div class="imp-filelist" id="impPickedList">
              <div v-for="p in picked" :key="p.path" class="imp-frow">
                <span class="ico" :class="extOf(p.path) === 'md' || extOf(p.path) === 'markdown' ? 'md' : extOf(p.path) === 'txt' ? 'txt' : 'one'">
                  {{ extOf(p.path) === 'md' || extOf(p.path) === 'markdown' ? 'MD' : extOf(p.path) === 'txt' ? 'TXT' : '1N' }}
                </span>
                <span class="info">
                  <span class="fname">{{ p.path }}</span>
                  <span class="fmeta">{{ fmtSize(p.file.size) }} · {{ extOf(p.path) === 'md' || extOf(p.path) === 'markdown' ? '将按 Markdown 解析' : extOf(p.path) === 'txt' ? '将按 TXT 解析' : '将按 OneNote 解析' }}</span>
                </span>
                <button type="button" class="imp-rm" aria-label="移除" @click="removePicked(p.path)">
                  <svg class="i"><use href="#i-x"></use></svg>
                </button>
              </div>
            </div>
          </template>
          <div v-else class="imp-empty-hint">
            还没有选择文件。不用先挑格式——选好文件后会自动识别扩展名并匹配解析方式。
          </div>

          <!-- 导入选项：上传前先定好，服务端解析完直接按这些选项自动落盘 -->
          <div class="imp-opts" v-if="picked.length || assets.length">
            <div class="imp-opt-line">
              <label for="impTarget">目标目录</label>
              <select id="impTarget" v-model="targetDir" class="imp-select">
                <option v-for="d in dirOptions" :key="d" :value="d">{{ d }}</option>
              </select>
            </div>
            <div class="imp-opt-line">
              <label>重名时</label>
              <span class="imp-radios">
                <label class="imp-radio"><input v-model="conflict" type="radio" name="impConflict" value="rename" /> 自动加序号 <small>(2)</small></label>
                <label class="imp-radio"><input v-model="conflict" type="radio" name="impConflict" value="skip" /> 跳过</label>
              </span>
            </div>
            <div class="imp-opt-line top">
              <label></label>
              <span class="imp-checks">
                <label class="imp-cbx">
                  <input v-model="keepDirs" type="checkbox" />
                  按 OneNote 节名 / 文件夹结构生成子目录
                </label>
                <label class="imp-cbx"><input v-model="keepMtime" type="checkbox" /> 保留原文件修改时间作为笔记时间</label>
              </span>
            </div>
          </div>
          <div class="imp-note" v-if="picked.length">
            上传完成后会<b>在后台自动解析并写入笔记</b>，关掉这个窗口、刷新页面或断网都不影响，回到导入弹窗就能看到进度和结果。
          </div>
          <div v-if="uploading" class="imp-upload">
            <div class="imp-upload-head">
              <span>正在上传文件…</span>
              <span class="imp-pct">{{ uploadPct }}%</span>
            </div>
            <div class="imp-bar"><i :style="{ width: uploadPct + '%' }"></i></div>
          </div>
        </template>

        <!-- ============ 第 2 步：后台处理中 ============ -->
        <template v-else-if="step === 2">
          <div class="imp-wait" id="impProgress">
            <div class="imp-wait-head">
              <span class="imp-phase">{{ phaseText }}</span>
              <span v-if="progressDetail" class="imp-pct">{{ progressDetail }} · {{ progressPct }}%</span>
            </div>
            <div class="imp-bar" :class="{ indet: progressPct === null }">
              <i :style="progressPct === null ? undefined : { width: progressPct + '%' }"></i>
            </div>
            <div class="imp-cur" v-if="job?.progress?.current">当前：{{ job.progress.current }}</div>
            <div class="imp-cur" v-if="job?.progress?.message">{{ job.progress.message }}</div>
            <div class="imp-note">
              上传完成即在后台处理，可以<b>关闭窗口、刷新或断网</b>，稍后回到导入会继续显示进度与结果。
            </div>
          </div>
        </template>

        <!-- ============ 第 3 步：结果 ============ -->
        <template v-else-if="step === 3 && job">
          <div class="imp-summary" id="impDoneSummary">
            <span class="ok">已导入 <b>{{ job.summary.imported }}</b> 篇</span>
            <span class="skip">跳过 <b>{{ job.summary.skipped }}</b> 篇</span>
            <span class="err">失败 <b>{{ job.summary.failed }}</b> 篇</span>
            <span v-if="job.status === 'cancelled'" class="imp-undone">已取消</span>
            <span v-if="undone" class="imp-undone">已撤销</span>
          </div>
          <div v-if="job.status === 'failed'" class="imp-error" role="alert">
            导入失败：{{ job.error || '未知原因' }}
          </div>
          <div v-else-if="job.status === 'cancelled'" class="imp-resume">
            任务已取消，已经导入的 <b>{{ job.summary.imported }}</b> 篇笔记仍然保留在左侧目录里。
          </div>
          <div class="imp-filelist" id="impResultList">
            <div v-if="!visibleResults.length" class="imp-empty-result">
              {{ job.status === 'cancelled' ? '任务已取消，本次没有写入任何笔记。' : '本次没有写入任何笔记。' }}
            </div>
            <div v-for="r in visibleResults" :key="r.index" class="imp-frow" :class="{ err: r.status === 'error' }">
              <span class="ico" :class="r.status === 'created' ? 'ok' : r.status === 'skipped' ? 'txt' : 'err'">
                {{ r.status === 'created' ? '✓' : r.status === 'skipped' ? '–' : '!' }}
              </span>
              <span class="info">
                <span class="fname">{{ r.title || '（无标题）' }}</span>
                <span class="fmeta">
                  <template v-if="r.status === 'created'">{{ r.dir }}<template v-if="r.images"> · {{ r.images }} 张图片</template></template>
                  <template v-else>{{ r.reason || '' }}</template>
                </span>
              </span>
              <button v-if="r.status === 'created' && r.id && !undone" type="button" class="imp-open" @click="openResult(r.id)">打开</button>
              <span v-else class="st" :class="r.status === 'created' ? 'ok' : r.status === 'skipped' ? 'warn' : 'err'">
                {{ r.status === 'created' ? '已导入' : r.status === 'skipped' ? '跳过' : '失败' }}
              </span>
            </div>
            <div v-if="hiddenResults > 0" class="imp-more">
              还有 {{ hiddenResults }} 篇未显示（已全部处理）。
            </div>
          </div>
          <div class="imp-note">
            导入的笔记已是普通 .md，出现在左侧目录里。不满意可以点下方「撤销本次导入」，把这批新建的笔记整体移入回收站。
          </div>
        </template>

        <div v-if="errMsg" class="imp-error" role="alert">{{ errMsg }}</div>
      </div>

      <div class="imp-foot">
        <!-- 第 1 步 -->
        <template v-if="step === 1">
          <span class="grow"></span>
          <button type="button" class="plain-btn" :disabled="uploading" @click="tryClose">取消</button>
          <button
            type="button"
            class="plain-btn primary"
            id="impNext"
            :disabled="uploading || !picked.length"
            @click="startImport"
          >
            {{ uploading ? `上传中 ${uploadPct}%` : '开始导入' }}
          </button>
        </template>

        <!-- 第 2 步 -->
        <template v-else-if="step === 2">
          <span class="grow"></span>
          <button type="button" class="plain-btn" id="impRunBg" @click="runInBackground">后台运行</button>
          <button type="button" class="plain-btn danger" id="impCancel" :disabled="cancelBusy" @click="cancelTask">
            {{ cancelBusy ? '取消中…' : '取消任务' }}
          </button>
        </template>

        <!-- 第 3 步 -->
        <template v-else>
          <button
            v-if="job && createdCount > 0 && !undone"
            type="button"
            class="plain-btn"
            id="impUndo"
            :disabled="undoBusy"
            @click="undoImport"
          >
            {{ undoBusy ? '撤销中…' : '撤销本次导入' }}
          </button>
          <span class="grow"></span>
          <button type="button" class="plain-btn" id="impAgain" @click="againImport">再导入一批</button>
          <button type="button" class="plain-btn primary" id="impDone" @click="finishImport">完成</button>
        </template>
      </div>
    </div>
  </div>
</template>
