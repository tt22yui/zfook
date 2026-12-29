<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { api } from '../api'
import { allDirPaths, closeImport, displayDir, ROOT_DIR, ROOT_LABEL, state, toast } from '../state'
import {
  abortUpload,
  beginUpload,
  importBg,
  isBgBusy,
  setDialogOpen,
  setUploadPct,
  showAttn,
  startBackground,
} from '../lib/importBg'

type Picked = { path: string; file: File }

const picked = ref<Picked[]>([])
const assets = ref<Picked[]>([])
const ignoredLocal = ref(0)
const dragOver = ref(false)
const listOpen = ref(false)

const targetDir = ref('')
const conflict = ref<'rename' | 'skip'>('rename')
const keepDirs = ref(true)
const keepMtime = ref(true)
const errMsg = ref('')

const dialogRef = ref<HTMLElement | null>(null)
const fileInput = ref<HTMLInputElement | null>(null)
const folderInput = ref<HTMLInputElement | null>(null)

const NOTE_EXT = new Set(['md', 'markdown', 'txt', 'one', 'onepkg'])
const IMG_EXT = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp'])

/* ---------------- 与后台任务状态机的绑定 ---------------- */

/** 上传中：靠状态机的 phase 判断，避免两处各存一份。 */
const uploading = computed(() => importBg.phase === 'upload')
const uploadPct = computed(() => importBg.uploadPct)

/* ---------------- 基础工具 ---------------- */

function extOf(name: string): string {
  const i = name.lastIndexOf('.')
  return i >= 0 ? name.slice(i + 1).toLowerCase() : ''
}

function fmtSize(n: number): string {
  if (n < 1024) return n + ' B'
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB'
  return (n / 1024 / 1024).toFixed(1) + ' MB'
}

const allFiles = computed<Picked[]>(() => [...picked.value, ...assets.value])
const totalBytes = computed(() => allFiles.value.reduce((s, p) => s + (p.file.size || 0), 0))
const uploadCount = computed(() => allFiles.value.length)
const uploadDoneCount = computed(() =>
  uploadCount.value ? Math.round((uploadPct.value / 100) * uploadCount.value) : 0
)

const dirOptions = computed(() => {
  const list = [ROOT_DIR, ...allDirPaths(state.roots)]
  const cur = targetDir.value || ROOT_DIR
  if (!list.includes(cur)) list.push(cur)
  return list
})

/** 下拉项展示名：root → 「根目录」，其余是去掉 root/ 前缀的相对路径 */
function optionLabel(d: string): string {
  return d === ROOT_DIR ? ROOT_LABEL : displayDir(d)
}

/**
 * 目标位置说明：
 * - 左上方入口 / 命令面板：默认导入到根目录，带文件夹的按原文件夹名在根目录下建目录，
 *   散文件放进「导入」目录；
 * - 目录右键「导入到此处…」：带入该文件夹。
 */
const targetNote = computed(() => {
  if (state.importSource === 'context') {
    return `来自目录右键「导入到此处…」：带入该目录 ${displayDir(targetDir.value || ROOT_DIR)}。`
  }
  return '默认导入到根目录：带文件夹的按原文件夹名在根目录下建目录，散文件放进「导入」目录。'
})

/* ---------------- 选文件 ---------------- */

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
  assets.value = Array.from(assetsByPath.values()).sort((a, b) => a.path.localeCompare(b.path))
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

function clearPicked() {
  picked.value = []
  assets.value = []
  ignoredLocal.value = 0
  listOpen.value = false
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

/* ---------------- 打开 / 关闭 ---------------- */

function resetAll() {
  picked.value = []
  assets.value = []
  ignoredLocal.value = 0
  dragOver.value = false
  listOpen.value = false
  conflict.value = 'rename'
  keepDirs.value = true
  keepMtime.value = true
  errMsg.value = ''
}

function onOpen() {
  resetAll()
  setDialogOpen(true)
  // 目标目录：'root' 或空都表示根目录
  targetDir.value = state.importDir || ROOT_DIR
}

watch(
  () => state.importOpen,
  (open) => {
    if (open) onOpen()
    else setDialogOpen(false)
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
 * 上传成功后**自动关闭弹窗并转入后台**（文件胶囊飞入侧栏按钮 + 轮询）；
 * 只有上传失败才留在弹窗里显示错误信息，并允许「重试上传」。
 */
async function startImport() {
  if (uploading.value || !picked.value.length) return
  if (isBgBusy()) {
    toast('已有后台导入任务在进行中，同一时间只支持一个')
    showAttn()
    return
  }
  errMsg.value = ''
  const dir = targetDir.value || ROOT_DIR // '' 与 'root' 都表示根目录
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
    // 上传成功即自动关闭弹窗，任务转入后台（不再有成功页 / 结果页）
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
        <button class="imp-x" type="button" aria-label="关闭" :disabled="uploading" @click="tryClose">
          <svg class="i"><use href="#i-x"></use></svg>
        </button>
      </div>

      <div
        class="imp-body"
        :class="{ 'is-drag': dragOver }"
        @dragover.prevent="dragOver = true"
        @dragleave.prevent="dragOver = false"
        @drop.prevent="onDrop"
      >
        <!-- 目标位置：根目录（顶层）或指定文件夹 -->
        <div class="imp-target" id="impTargetInfo">
          <div class="imp-target-row">
            <span class="imp-target-lab">导入到</span>
            <select id="impTarget" v-model="targetDir" class="imp-select imp-target-select" aria-label="导入到目录">
              <option v-for="d in dirOptions" :key="d" :value="d">{{ optionLabel(d) }}</option>
            </select>
          </div>
          <span class="imp-target-note" id="impTargetNote">{{ targetNote }}</span>
        </div>

        <!-- 空态：一个拖拽区，不区分文件类型 -->
        <template v-if="!allFiles.length">
          <button type="button" class="imp-pick" id="impPick" @click="openFilePicker">
            <span class="imp-pick-ico">
              <svg class="i"><use href="#i-import"></use></svg>
            </span>
            <span class="imp-pick-main">
              <span class="imp-pick-t">把文件或文件夹拖到这里</span>
              <span class="imp-pick-s">或点击选择文件 · 选择文件夹（整文件夹拖入会保留目录结构）</span>
            </span>
          </button>
          <div class="imp-pick-actions">
            <button type="button" class="imp-link" id="impFileBtn" @click="openFilePicker">
              <svg class="i"><use href="#i-file"></use></svg>选择文件
            </button>
            <span class="imp-sep">·</span>
            <button type="button" class="imp-link" id="impFolderBtn" @click="openFolderPicker">
              <svg class="i"><use href="#i-folder"></use></svg>选择文件夹
            </button>
          </div>
          <div class="imp-hint" id="impPickHint">按拖入的文件自动适配导入规则，无需选择类型</div>
          <div v-if="ignoredLocal" class="imp-hint" id="impIgnoredHint">已忽略 {{ ignoredLocal }} 个不支持的文件</div>
        </template>

        <!-- 已选：只报文件数与总大小（可展开看名字，不带类型标签） -->
        <template v-else>
          <div class="imp-picked" id="impPicked">
            <div class="imp-picked-row">
              <span class="imp-picked-ic">
                <svg class="i"><use href="#i-file"></use></svg>
              </span>
              <div class="imp-picked-info">
                <div class="imp-picked-t">
                  已选 <b id="impPickedCount">{{ uploadCount }}</b> 个文件 ·
                  <span class="imp-picked-size" id="impPickedSize">{{ fmtSize(totalBytes) }}</span>
                </div>
                <button type="button" class="imp-link imp-picked-toggle" id="impPickedToggle" @click="listOpen = !listOpen">
                  {{ listOpen ? '收起列表' : '查看列表' }}
                </button>
              </div>
              <span class="grow"></span>
              <button v-if="!uploading" type="button" class="imp-link" id="impPickedAdd" @click="openFilePicker">继续添加</button>
              <button v-if="!uploading" type="button" class="imp-link" id="impPickedClear" @click="clearPicked">清空</button>
            </div>
            <div v-if="listOpen" class="imp-picked-list" id="impPickedList">
              <div v-for="p in allFiles" :key="p.path" class="imp-picked-f">
                <span class="nm" :title="p.path">{{ p.path }}</span>
                <span class="sz">{{ fmtSize(p.file.size) }}</span>
              </div>
            </div>
            <div v-if="!picked.length" class="imp-hint imp-picked-hint">还需要至少选择一个笔记文件</div>
            <div v-else-if="ignoredLocal" class="imp-hint imp-picked-hint">已忽略 {{ ignoredLocal }} 个不支持的文件</div>
          </div>

          <!-- 导入选项：两行直接可见、默认已选好 -->
          <div class="imp-opts" v-if="!uploading">
            <div class="imp-opt-line">
              <label>重名时</label>
              <span class="imp-radios">
                <label class="imp-radio"><input v-model="conflict" type="radio" name="impConflict" value="rename" /> 自动加序号 <small>(2)</small></label>
                <label class="imp-radio"><input v-model="conflict" type="radio" name="impConflict" value="skip" /> 跳过</label>
              </span>
            </div>
            <div class="imp-opt-line top">
              <label>选项</label>
              <span class="imp-checks">
                <label class="imp-cbx">
                  <input v-model="keepDirs" type="checkbox" id="impKeepDirs" />
                  保留目录结构 <small>按拖入的相对路径建子目录</small>
                </label>
                <label class="imp-cbx"><input v-model="keepMtime" type="checkbox" id="impKeepMtime" /> 保留修改时间</label>
              </span>
            </div>
          </div>
        </template>

        <!-- 上传中：只讲上传，不展示解析 / 写入过程 -->
        <div v-if="uploading" class="imp-upload" id="impUpload">
          <div class="imp-upload-head">
            <span>正在上传…</span>
            <span class="imp-pct" id="impUploadPct">{{ uploadPct }}%</span>
          </div>
          <div class="imp-bar"><i :style="{ width: uploadPct + '%' }"></i></div>
          <div class="imp-upload-meta">
            <span id="impUploadMeta">{{ uploadDoneCount }} / {{ uploadCount }} 个文件</span>
            <span>上传完成后自动转入后台，可关闭窗口</span>
          </div>
        </div>

        <!-- 只有上传失败才在弹窗里显示错误 -->
        <div v-if="errMsg" class="imp-error imp-errbox" id="impError" role="alert">
          <svg class="i"><use href="#i-info"></use></svg>
          <div class="imp-err-text">
            <div class="imp-err-t">上传失败</div>
            <div class="imp-err-d">{{ errMsg }}</div>
          </div>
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
      </div>

      <div class="imp-foot">
        <span class="grow"></span>
        <button type="button" class="plain-btn" id="impCancel" :disabled="uploading" @click="tryClose">
          {{ uploading ? '上传中…' : '取消' }}
        </button>
        <button
          type="button"
          class="plain-btn primary"
          id="impNext"
          :disabled="uploading || !picked.length"
          @click="startImport"
        >
          {{ uploading ? `上传中 ${uploadPct}%` : errMsg ? '重试上传' : '上传' }}
        </button>
      </div>
    </div>
  </div>
</template>
