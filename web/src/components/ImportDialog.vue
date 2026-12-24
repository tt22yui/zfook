<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import type { ImportAnalyzeResp, ImportCommitResp, ImportItem } from '../api'
import {
  allDirPaths,
  closeImport,
  openNote,
  refreshTags,
  refreshTrash,
  refreshTree,
  state,
  toast,
} from '../state'
import type { TreeNode } from '../types'

type Picked = { path: string; file: File }

const step = ref<1 | 2 | 3>(1)
const busy = ref(false)
const errMsg = ref('')
const picked = ref<Picked[]>([])
const assets = ref<Picked[]>([])
const ignoredLocal = ref(0)
const dragOver = ref(false)

const analysis = ref<ImportAnalyzeResp | null>(null)
const previewRoots = ref<TreeNode[]>([])

const targetDir = ref('inbox')
const conflict = ref<'rename' | 'skip'>('rename')
const keepDirs = ref(true)
const keepMtime = ref(true)

const commitRes = ref<ImportCommitResp | null>(null)
const undoBusy = ref(false)
const undone = ref(false)

const fileInput = ref<HTMLInputElement | null>(null)
const folderInput = ref<HTMLInputElement | null>(null)

const NOTE_EXT = new Set(['md', 'markdown', 'txt', 'one', 'onepkg'])
const IMG_EXT = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp'])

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

const hasDirs = computed(() => !!analysis.value && analysis.value.items.some((it) => it.status === 'ok' && it.dir))

interface PreviewRow {
  item: ImportItem
  index: number
  title: string
  dir: string
  rowState: 'ok' | 'rename' | 'skip' | 'error'
}

function joinDir(base: string, sub: string): string {
  const b = base.replace(/^\/+|\/+$/g, '')
  const s = sub.replace(/^\/+|\/+$/g, '')
  if (!s) return b || 'inbox'
  return b ? b + '/' + s : s
}

const previewRows = computed<PreviewRow[]>(() => {
  const an = analysis.value
  if (!an) return []
  const used = new Map<string, Set<string>>()
  const addExisting = (roots: TreeNode[]) => {
    const walk = (list: TreeNode[]) => {
      for (const n of list) {
        let set = used.get(n.path)
        if (!set) {
          set = new Set()
          used.set(n.path, set)
        }
        for (const note of n.notes || []) set.add((note.title || '').trim())
        walk(n.dirs || [])
      }
    }
    walk(roots)
  }
  addExisting(previewRoots.value.length ? previewRoots.value : state.roots)

  const out: PreviewRow[] = []
  an.items.forEach((item, index) => {
    if (item.status !== 'ok') {
      out.push({ item, index, title: item.title, dir: '', rowState: 'error' })
      return
    }
    const dir = keepDirs.value && item.dir ? joinDir(targetDir.value, item.dir) : targetDir.value || 'inbox'
    let set = used.get(dir)
    if (!set) {
      set = new Set()
      used.set(dir, set)
    }
    const base = (item.title || '').trim() || '无标题'
    let title = base
    let rowState: PreviewRow['rowState'] = 'ok'
    if (set.has(base)) {
      if (conflict.value === 'skip') {
        rowState = 'skip'
      } else {
        let n = 2
        while (set.has(`${base} (${n})`)) n++
        title = `${base} (${n})`
        rowState = 'rename'
      }
    }
    if (rowState !== 'skip') set.add(title)
    out.push({ item, index, title, dir, rowState })
  })
  return out
})

const sum = computed(() => {
  let okCount = 0
  let errCount = 0
  let images = 0
  let renamed = 0
  let skipped = 0
  for (const r of previewRows.value) {
    if (r.rowState === 'error') {
      errCount++
      continue
    }
    okCount++
    images += r.item.images || 0
    if (r.rowState === 'rename') renamed++
    if (r.rowState === 'skip') skipped++
  }
  return { okCount, errCount, images, renamed, skipped }
})

const summaryText = computed(() => {
  const s = sum.value
  const parts = [`将导入 ${s.okCount} 篇笔记`]
  if (s.images > 0) parts.push(`${s.images} 张图片`)
  let text = parts.join(' · ')
  const extra: string[] = []
  if (s.renamed > 0) extra.push(`${s.renamed} 篇同名将自动加序号`)
  if (s.skipped > 0) extra.push(`${s.skipped} 篇同名将跳过`)
  if (s.errCount > 0) extra.push(`${s.errCount} 篇解析失败不会导入`)
  if (extra.length) text += '；' + extra.join('，')
  return text
})

const visibleRows = computed(() => previewRows.value.slice(0, 300))

const firstError = computed(() => {
  const hit = previewRows.value.find((r) => r.rowState === 'error')
  return hit?.item.error || ''
})

function extOf(name: string): string {
  const i = name.lastIndexOf('.')
  return i >= 0 ? name.slice(i + 1).toLowerCase() : ''
}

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
  if (busy.value) return
  fileInput.value?.click()
}

function openFolderPicker() {
  if (busy.value) return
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
  if (busy.value) return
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

function fmtBadge(format: string): string {
  if (format === 'one') return '1N'
  if (format === 'md') return 'MD'
  return 'TXT'
}

function itemMeta(it: ImportItem): string {
  const parts: string[] = []
  if (it.format === 'one') parts.push('OneNote')
  else if (it.format === 'md') parts.push('Markdown')
  else parts.push('TXT' + (it.note ? ' · ' + it.note : ''))
  if (it.chars) parts.push(it.chars + ' 字')
  if (it.images) parts.push(it.images + ' 张图片')
  if (it.tags?.length) parts.push(it.tags.map((t) => '#' + t).join(' '))
  return parts.join(' · ')
}

function resetAll() {
  step.value = 1
  busy.value = false
  errMsg.value = ''
  picked.value = []
  assets.value = []
  ignoredLocal.value = 0
  dragOver.value = false
  analysis.value = null
  previewRoots.value = []
  commitRes.value = null
  undoBusy.value = false
  undone.value = false
  conflict.value = 'rename'
  keepDirs.value = true
  keepMtime.value = true
}

watch(
  () => state.importOpen,
  (open) => {
    if (open) {
      resetAll()
      targetDir.value = state.importDir || 'inbox'
    }
  }
)

function tryClose() {
  if (busy.value) return
  closeImport()
}

function onBackdrop(e: MouseEvent) {
  if (e.target === e.currentTarget) tryClose()
}

async function analyze() {
  if (!picked.value.length) return
  busy.value = true
  errMsg.value = ''
  try {
    const payload = [...picked.value, ...assets.value].map((p) => ({ path: p.path, file: p.file }))
    const resp = await api.importAnalyze(payload)
    analysis.value = resp
    // 冲突预览用完整目录树（不受左侧搜索/标签筛选影响）
    try {
      previewRoots.value = await api.tree('', '')
    } catch {
      previewRoots.value = state.roots
    }
    if (resp.items.length === 0) {
      errMsg.value = '没有解析出可导入的笔记'
      return
    }
    keepDirs.value = true
    step.value = 2
  } catch (e: any) {
    errMsg.value = e?.message || String(e)
  } finally {
    busy.value = false
  }
}

async function commit() {
  if (!analysis.value || busy.value) return
  busy.value = true
  errMsg.value = ''
  try {
    const r = await api.importCommit({
      id: analysis.value.id,
      targetDir: targetDir.value || 'inbox',
      conflict: conflict.value,
      keepDirs: keepDirs.value && hasDirs.value,
      keepMtime: keepMtime.value,
    })
    commitRes.value = r
    undone.value = false
    step.value = 3
    await Promise.all([
      refreshTree().catch(() => {}),
      refreshTags().catch(() => {}),
      refreshTrash().catch(() => {}),
    ])
  } catch (e: any) {
    const status = e?.status
    if (status === 410) {
      // 会话过期 / 已提交：回到第一步重新选择
      analysis.value = null
      step.value = 1
      errMsg.value = e?.message || '导入会话已过期，请重新选择文件'
    } else {
      errMsg.value = e?.message || String(e)
    }
  } finally {
    busy.value = false
  }
}

function backTo() {
  if (busy.value) return
  errMsg.value = ''
  if (step.value === 2) step.value = 1
}

async function onNext() {
  if (busy.value) return
  if (step.value === 1) await analyze()
  else if (step.value === 2) await commit()
  else tryClose()
}

async function undoImport() {
  const cr = commitRes.value
  if (!cr || undoBusy.value || undone.value) return
  const ids = cr.results.filter((r) => r.status === 'created' && r.id).map((r) => r.id!)
  if (!ids.length) return
  undoBusy.value = true
  try {
    for (const id of ids) await api.deleteNote(id)
    undone.value = true
    await Promise.all([
      refreshTree().catch(() => {}),
      refreshTags().catch(() => {}),
      refreshTrash().catch(() => {}),
    ])
    toast(`已撤销本次导入，${ids.length} 篇笔记已移入回收站`)
  } catch (e: any) {
    toast('撤销失败：' + (e?.message || e))
  } finally {
    undoBusy.value = false
  }
}

async function openResult(id?: string) {
  if (!id) return
  tryClose()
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
        <button class="imp-x" type="button" aria-label="关闭" :disabled="busy" @click="tryClose">
          <svg class="i"><use href="#i-x"></use></svg>
        </button>
      </div>

      <div class="imp-steps" aria-hidden="true">
        <span class="imp-st" :class="{ on: step === 1, done: step > 1 }"><span class="n">1</span>来源</span>
        <span class="ln"></span>
        <span class="imp-st" :class="{ on: step === 2, done: step > 2 }"><span class="n">2</span>确认</span>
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
        <!-- ============ 第 1 步：选择来源 ============ -->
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
        </template>

        <!-- ============ 第 2 步：确认预览 ============ -->
        <template v-else-if="step === 2 && analysis">
          <div class="imp-filelist" id="impPreviewList">
            <div
              v-for="r in visibleRows"
              :key="r.index"
              class="imp-frow"
              :class="{ err: r.rowState === 'error' }"
              :data-state="r.rowState"
            >
              <span class="ico" :class="r.item.format === 'md' ? 'md' : r.item.format === 'txt' ? 'txt' : 'one'">{{ fmtBadge(r.item.format) }}</span>
              <span class="info">
                <span class="fname">{{ r.item.status === 'ok' ? r.title : r.item.source }}</span>
                <span class="fmeta" v-if="r.rowState === 'error'">解析失败：{{ r.item.error || '未知错误' }} · 不会导入</span>
                <span class="fmeta" v-else>
                  {{ r.dir }}<template v-if="r.rowState === 'rename'">（原名「{{ r.item.title }}」）</template>
                  <template v-if="itemMeta(r.item)"> · {{ itemMeta(r.item) }}</template>
                </span>
              </span>
              <span class="st" :class="r.rowState === 'error' ? 'err' : r.rowState === 'skip' ? 'warn' : r.rowState === 'rename' ? 'run' : ''">
                {{ r.rowState === 'error' ? '失败' : r.rowState === 'skip' ? '跳过' : r.rowState === 'rename' ? '将加序号' : '待导入' }}
              </span>
            </div>
            <div v-if="previewRows.length > visibleRows.length" class="imp-more">
              还有 {{ previewRows.length - visibleRows.length }} 篇未显示，导入时会一并处理。
            </div>
          </div>

          <div class="imp-opts">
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
                <label class="imp-cbx" :class="{ disabled: !hasDirs }">
                  <input v-model="keepDirs" type="checkbox" :disabled="!hasDirs" />
                  按 OneNote 节名 / 文件夹结构生成子目录
                  <small v-if="!hasDirs">（本次没有可保留的目录层级）</small>
                </label>
                <label class="imp-cbx"><input v-model="keepMtime" type="checkbox" /> 保留原文件修改时间作为笔记时间（Markdown）</label>
              </span>
            </div>
          </div>
          <div class="imp-note" id="impSummary">{{ summaryText }}。</div>
          <div v-if="sum.okCount === 0" class="imp-error" role="alert">
            没有可导入的笔记{{ firstError ? '：' + firstError : '' }}
          </div>
        </template>

        <!-- ============ 第 3 步：落盘结果 ============ -->
        <template v-else-if="step === 3 && commitRes">
          <div v-if="busy" class="imp-progress"><i></i></div>
          <div class="imp-summary" id="impDoneSummary">
            <span class="ok">已导入 <b>{{ commitRes.summary.imported }}</b> 篇</span>
            <span class="skip">跳过 <b>{{ commitRes.summary.skipped }}</b> 篇</span>
            <span class="err">失败 <b>{{ commitRes.summary.failed }}</b> 篇</span>
            <span v-if="undone" class="imp-undone">已撤销</span>
          </div>
          <div class="imp-filelist" id="impResultList">
            <div v-for="r in commitRes.results" :key="r.index" class="imp-frow" :class="{ err: r.status === 'error' }">
              <span class="ico" :class="r.status === 'created' ? 'ok' : r.status === 'skipped' ? 'txt' : 'err'">
                {{ r.status === 'created' ? '✓' : r.status === 'skipped' ? '–' : '!' }}
              </span>
              <span class="info">
                <span class="fname">{{ r.status === 'created' ? r.title : r.title || '（无标题）' }}</span>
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
          </div>
          <div class="imp-note">
            导入的笔记已是普通 .md，出现在左侧目录里。不满意可以点下方「撤销本次导入」，把这批新建的笔记整体移入回收站。
          </div>
        </template>

        <div v-if="busy" class="imp-loading">
          <span class="spinner"></span>{{ step === 1 ? '正在解析文件…' : step === 2 ? '正在写入笔记…' : '处理中…' }}
        </div>
        <div v-if="errMsg" class="imp-error" role="alert">{{ errMsg }}</div>
      </div>

      <div class="imp-foot">
        <button v-if="step === 2" type="button" class="plain-btn" :disabled="busy" @click="backTo">上一步</button>
        <span class="grow"></span>
        <button v-if="step === 3 && commitRes && commitRes.summary.imported > 0 && !undone" type="button" class="plain-btn" id="impUndo" :disabled="undoBusy || busy" @click="undoImport">
          {{ undoBusy ? '撤销中…' : '撤销本次导入' }}
        </button>
        <button v-if="step < 3" type="button" class="plain-btn" :disabled="busy" @click="tryClose">取消</button>
        <button
          v-if="step < 3"
          type="button"
          class="plain-btn primary"
          id="impNext"
          :disabled="busy || (step === 1 && !picked.length) || (step === 2 && sum.okCount === 0)"
          @click="onNext"
        >
          {{ busy ? (step === 1 ? '解析中…' : '导入中…') : step === 1 ? '下一步' : '开始导入' }}
        </button>
        <button v-if="step === 3" type="button" class="plain-btn primary" id="impDone" @click="tryClose">完成</button>
      </div>
    </div>
  </div>
</template>
