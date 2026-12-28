<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { api } from '../api'
import type { ImportJob } from '../api'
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
import {
  abortUpload,
  beginUpload,
  cancelBg,
  importBg,
  isActiveStatus,
  isBgBusy,
  jobPct,
  resetImportBg,
  setDialogOpen,
  setUploadPct,
  showAttn,
  startBackground,
} from '../lib/importBg'

type Picked = { path: string; file: File }

/** 结果列表最多渲染多少行（几千篇时 DOM 会拖死浏览器）。 */
const MAX_ROWS = 200

const step = ref<1 | 2 | 3>(1)
const errMsg = ref('')
const picked = ref<Picked[]>([])
const assets = ref<Picked[]>([])
const ignoredLocal = ref(0)
const dragOver = ref(false)

const targetDir = ref('inbox')
const conflict = ref<'rename' | 'skip'>('rename')
const keepDirs = ref(true)
const keepMtime = ref(true)

const undoBusy = ref(false)
const undone = ref(false)

const dialogRef = ref<HTMLElement | null>(null)
const fileInput = ref<HTMLInputElement | null>(null)
const folderInput = ref<HTMLInputElement | null>(null)

const NOTE_EXT = new Set(['md', 'markdown', 'txt', 'one', 'onepkg'])
const IMG_EXT = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp'])

/* ---------------- 与后台任务状态机的绑定 ---------------- */

/** 上传中：靠状态机的 phase 判断，避免两处各存一份。 */
const uploading = computed(() => importBg.phase === 'upload')
const uploadPct = computed(() => importBg.uploadPct)
const job = computed<ImportJob | null>(() => importBg.job)
const cancelling = computed(() => importBg.cancelling)

/* ---------------- 基础工具 ---------------- */

function extOf(name: string): string {
  const i = name.lastIndexOf('.')
  return i >= 0 ? name.slice(i + 1).toLowerCase() : ''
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
const progressPct = computed<number | null>(() => jobPct(job.value))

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

/**
 * 需求 4：顶部入口（侧栏导入按钮 / 命令面板）固定导到根目录 inbox，不再跟随左侧当前选中目录；
 * 目录右键「导入到此处…」则带入该目录。
 */
const targetNote = computed(() => {
  if (state.importSource === 'context') return `来自目录右键「导入到此处…」：带入该目录 ${targetDir.value || 'inbox'}。`
  return '顶部入口：固定导入到根目录 inbox，不再跟随左侧当前选中目录。'
})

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

/* ---------------- 完成后刷新目录 ---------------- */

/** 结果页 / 撤销后刷新：目标目录若折叠则先展开（含所有祖先），否则新笔记在树里看不见 */
async function refreshAfterImport() {
  const dir = (importBg.targetDir || state.importDir || 'inbox').trim() || 'inbox'
  expandPath(dir)
  persistPrefs()
  await Promise.all([refreshTree().catch(() => {}), refreshTrash().catch(() => {})])
}

/* ---------------- 打开 / 关闭 ---------------- */

function resetAll() {
  step.value = 1
  errMsg.value = ''
  picked.value = []
  assets.value = []
  ignoredLocal.value = 0
  dragOver.value = false
  conflict.value = 'rename'
  keepDirs.value = true
  keepMtime.value = true
  undoBusy.value = false
  undone.value = false
}

/** 打开弹窗时按状态机当前阶段落到对应步骤。 */
function onOpen() {
  resetAll()
  setDialogOpen(true)
  const phase = importBg.phase
  if (phase === 'upload' || phase === 'fly' || phase === 'bg') {
    targetDir.value = importBg.targetDir || state.importDir || 'inbox'
    if (importBg.job) undone.value = importBg.job.undone
    step.value = 2
    return
  }
  if (phase === 'done') {
    targetDir.value = importBg.targetDir || state.importDir || 'inbox'
    if (importBg.job) undone.value = importBg.job.undone
    step.value = 3
    return
  }
  // 空闲：清掉上一次的终态结果（失败 / 取消留下的），回到第 1 步
  resetImportBg()
  targetDir.value = state.importDir || 'inbox'
  step.value = 1
}

watch(
  () => state.importOpen,
  (open) => {
    if (open) onOpen()
    else setDialogOpen(false)
  }
)

/** 后台任务阶段 / 状态变化：弹窗开着就同步到对应步骤 */
watch(
  () => importBg.phase,
  (phase) => {
    if (!state.importOpen) return
    if (phase === 'done') {
      step.value = 3
      if (importBg.job) undone.value = importBg.job.undone
      return
    }
    if (phase === 'bg' && step.value === 1) step.value = 2
    if (phase !== 'idle') return
    if (importBg.job && !isActiveStatus(importBg.job.status)) {
      // 失败 / 取消：终态结果已经落在 store 里，切到结果页
      step.value = 3
      return
    }
    if (step.value === 2 && !importBg.job) {
      // 任务在服务端过期被清理（连续 404）：别停在「处理中」，回到第 1 步并说明原因
      step.value = 1
      errMsg.value = '导入任务已过期，请重新选择文件'
    }
  }
)

onBeforeUnmount(() => setDialogOpen(false))

function tryClose() {
  if (uploading.value) return // 上传进行中先不让关，避免半截上传
  closeImport()
}

function onBackdrop(e: MouseEvent) {
  if (e.target === e.currentTarget) tryClose()
}

/** 弹窗中心（飞入动画的起点） */
function dialogCenter(): { x: number; y: number } {
  const el = dialogRef.value
  const r = el
    ? el.getBoundingClientRect()
    : { left: 0, top: 0, width: window.innerWidth, height: window.innerHeight }
  return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height * 0.58) }
}

/**
 * 上传并创建后台任务。
 * 上传 0→100% 后**自动关闭弹窗并转入后台**（文件胶囊飞入侧栏按钮 + 轮询），
 * 不再需要用户点「后台运行」确认。
 */
async function startImport() {
  if (uploading.value || !picked.value.length) return
  if (isBgBusy()) {
    toast('已有后台导入任务在进行中，同一时间只支持一个')
    showAttn()
    return
  }
  errMsg.value = ''
  const dir = targetDir.value || 'inbox'
  const names = picked.value.map((p) => p.path)
  const payload = [...picked.value, ...assets.value].map((p) => ({ path: p.path, file: p.file }))
  beginUpload(picked.value.length, dir, names)
  try {
    const resp = await api.importCreateJob(
      payload,
      { targetDir: dir, conflict: conflict.value, keepDirs: keepDirs.value, keepMtime: keepMtime.value },
      (p) => setUploadPct(p)
    )
    if (!resp?.id) throw new Error('上传失败：服务端没有返回任务号')
    const from = dialogCenter()
    startBackground({ jobId: resp.id, targetDir: dir, fileCount: names.length, fileNames: names, from })
    // 上传完成即自动关闭弹窗，任务转入后台（不需要再点「后台运行」）
    closeImport()
  } catch (e: any) {
    abortUpload()
    if (e?.status === 409) {
      // 服务端互斥：已有后台任务在跑（例如另一个标签页发起的）
      toast('已有后台导入任务在进行中，同一时间只支持一个')
      showAttn()
    }
    errMsg.value = e?.message || String(e)
  }
}

/** 取消当前任务（第 2 步）：服务端收尾后由状态机把终态推进结果页。 */
async function cancelTask() {
  errMsg.value = ''
  await cancelBg()
}

async function undoImport() {
  const j = job.value
  if (!j || undoBusy.value || undone.value) return
  undoBusy.value = true
  try {
    const r = await api.importUndoJob(j.id)
    undone.value = true
    if (importBg.job) importBg.job.undone = true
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
  resetImportBg()
  resetAll()
  step.value = 1
}

/** 完成：关闭弹窗（完成态随之静默复位，按钮回默认箭头）。 */
function finishImport() {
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
    <div class="sheet import-dlg" id="importDlg" ref="dialogRef">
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
          <!-- 需求 4：目标目录与来源说明（顶部入口固定 inbox / 右键入口带入该目录） -->
          <div class="imp-target" id="impTargetInfo">
            <span class="imp-target-lab">目标目录</span>
            <span class="imp-target-dir" id="impTargetDir">{{ targetDir || 'inbox' }}</span>
            <span class="imp-target-note" id="impTargetNote">{{ targetNote }}</span>
          </div>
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
            上传完成后会<b>自动转入后台解析并写入笔记</b>（弹窗自动关闭，侧栏导入按钮变「后台导入中」），
            点按钮可看进度 / 取消；完成后会自动刷新目录树并展开目标目录，不需要再确认。
          </div>
          <div v-if="uploading" class="imp-upload">
            <div class="imp-upload-head">
              <span>正在上传文件…</span>
              <span class="imp-pct">{{ uploadPct }}%</span>
            </div>
            <div class="imp-bar"><i :style="{ width: uploadPct + '%' }"></i></div>
          </div>
        </template>

        <!-- ============ 第 2 步：后台处理中（重新打开查看时可见） ============ -->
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
              任务已在后台处理（不需要点「后台运行」），可以<b>关闭窗口、刷新或断网</b>；
              侧栏导入按钮会显示后台进度，点它可查看进度 / 取消任务。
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
            导入的笔记已是普通 .md，出现在左侧目录里（已自动刷新并展开目标目录）。不满意可以点下方「撤销本次导入」，把这批新建的笔记整体移入回收站。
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

        <!-- 第 2 步（重新打开查看时）：不再需要「后台运行」确认，上传完已自动转后台 -->
        <template v-else-if="step === 2">
          <span class="grow"></span>
          <button type="button" class="plain-btn" id="impHide" @click="tryClose">关闭</button>
          <button type="button" class="plain-btn danger" id="impCancel" :disabled="cancelling" @click="cancelTask">
            {{ cancelling ? '取消中…' : '取消任务' }}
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
