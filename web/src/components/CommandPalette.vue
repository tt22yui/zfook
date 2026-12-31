<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { api } from '../api'
import {
  displayDir,
  newDraft,
  openDirInput,
  openImport,
  openNote,
  ROOT_DIR,
  ROOT_LABEL,
  showTrash,
  state,
  toast,
  toggleTheme,
} from '../state'
import type { NoteMeta, SearchHit } from '../types'
import { escHTML, when } from '../lib/utils'
import { renderDoc } from '../lib/markdown'

interface PItem {
  type: 'note' | 'cmd'
  icon: string
  /** 纯文本标题（用于 aria / 调试） */
  title: string
  /** 已转义 HTML + <mark> 高亮的标题 */
  titleHTML: string
  /** 片段（笔记）：服务端已转义 HTML，仅保留 <mark> */
  snippetHTML?: string
  /** 副标题（已转义 HTML，含高亮） */
  subHTML?: string
  kbd?: string
  /** 笔记项：用于右侧预览 */
  noteId?: string
  updated?: string
  dir?: string
  run: () => void
}

interface PreviewNote {
  id: string
  title: string
  dir: string
  updated: string
  content: string
}

const query = ref('')
/** 当前列表实际对应的查询词（用于预览高亮，跟防抖后的结果同步） */
const appliedQuery = ref('')
const items = ref<PItem[]>([])
const active = ref(0)
const loading = ref(false)
const total = ref(0)
const inputRef = ref<HTMLInputElement | null>(null)
const listRef = ref<HTMLElement | null>(null)
const prevBodyRef = ref<HTMLElement | null>(null)

type SearchScope = 'all' | 'title' | 'body'
const SCOPES: { id: SearchScope; label: string }[] = [
  { id: 'all', label: '全部' },
  { id: 'title', label: '标题' },
  { id: 'body', label: '正文' },
]
const scope = ref<SearchScope>('all')
/** 最近笔记标题（空态无结果时作为可点击的搜索建议） */
const recentTitles = ref<string[]>([])
const suggestions = computed(() => {
  const list = recentTitles.value.slice(0, 3)
  return list.length ? list : ['搜索', '导入', '笔记']
})
/** 回车意图：结果还在路上时按 Enter，结果到达后自动打开高亮项（回车始终有响应） */
let wantOpen = false

let loadSeq = 0
let previewSeq = 0
let debounceTimer: ReturnType<typeof setTimeout> | undefined

const previewNote = ref<PreviewNote | null>(null)
const previewHtml = ref('')
const previewHits = ref(0)
const previewLoading = ref(false)
const previewError = ref('')
const previewKey = ref(0)
/** 预览缓存：key = id@updated，限制条数（LRU：命中时移到末尾） */
const previewCache = new Map<string, PreviewNote>()
const PREVIEW_CACHE_MAX = 30

const groups: Record<string, string> = { note: '笔记', cmd: '命令' }

const activeItem = computed<PItem | null>(() => items.value[active.value] || null)
const activeNoteId = computed(() => {
  const it = activeItem.value
  return it && it.type === 'note' && it.noteId ? it.noteId : ''
})
const activeUpdated = computed(() => activeItem.value?.updated || '')
const noNotes = computed(() => !!appliedQuery.value && !items.value.some((it) => it.type === 'note'))
const previewTitleHTML = computed(() => markAllHtml(previewNote.value?.title || '无标题', appliedQuery.value))
const previewDirHTML = computed(() => markAllHtml(displayDir(previewNote.value?.dir || ROOT_DIR), appliedQuery.value))

function close() {
  state.paletteOpen = false
}

/**
 * 安全高亮：在**原始文本**上计算命中区间，再按区间逐段 escHTML 并包 <mark>
 * （不能先在转义后的字符串上找命中：`A & B` 里的 `&amp;` 会被 `a` 拆成 `&<mark>a</mark>mp;`）。
 * 不拼接任何未转义的用户输入。
 */
function markAllHtml(text: string, q: string): string {
  const rawText = text || ''
  const raw = (q || '').trim()
  if (!raw) return escHTML(rawText)
  const needle = raw.toLowerCase()
  const lower = rawText.toLowerCase()
  if (!needle) return escHTML(rawText)
  let out = ''
  let from = 0
  for (;;) {
    const i = lower.indexOf(needle, from)
    if (i < 0) {
      out += escHTML(rawText.slice(from))
      break
    }
    out += escHTML(rawText.slice(from, i)) + '<mark>' + escHTML(rawText.slice(i, i + needle.length)) + '</mark>'
    from = i + needle.length
  }
  return out
}

function dirText(dir: string): string {
  const d = displayDir((dir || ROOT_DIR).trim())
  return d === ROOT_LABEL ? d : d.split('/').join(' / ')
}

function noteSubHTML(dir: string, updated: string, q: string): string {
  return markAllHtml(dirText(dir), q) + ' · ' + escHTML(when(updated))
}

/** 清空右侧预览（无命中时不再残留上一篇正文） */
function clearPreview() {
  previewSeq++
  previewNote.value = null
  previewHtml.value = ''
  previewHits.value = 0
  previewError.value = ''
  previewLoading.value = false
}

function openNoteSafe(id: string) {
  state.railOpen = false
  openNote(id).catch((e: any) => toast('打开失败：' + (e?.message || e)))
}

function newDraftSafe(dir?: string, initial?: string) {
  state.railOpen = false
  newDraft(dir, initial).catch((e: any) => toast('新建失败：' + (e?.message || e)))
}

function noteItemFromHit(hit: SearchHit, q: string): PItem {
  const title = hit.title || '无标题'
  const dir = hit.dir || ROOT_DIR
  return {
    type: 'note',
    icon: 'file',
    title,
    titleHTML: markAllHtml(title, q),
    snippetHTML: hit.snippet || '',
    subHTML: noteSubHTML(dir, hit.updated, q),
    noteId: hit.id,
    updated: hit.updated,
    dir,
    run: () => openNoteSafe(hit.id),
  }
}

function noteItemFromMeta(n: NoteMeta, q: string): PItem {
  const title = n.title || '无标题'
  const dir = n.dir || ROOT_DIR
  return {
    type: 'note',
    icon: 'file',
    title,
    titleHTML: markAllHtml(title, q),
    subHTML: noteSubHTML(dir, n.updated, q),
    noteId: n.id,
    updated: n.updated,
    dir,
    run: () => openNoteSafe(n.id),
  }
}

function cmdItem(
  icon: string,
  title: string,
  sub: string,
  run: () => void,
  q: string,
  kbd?: string
): PItem {
  return {
    type: 'cmd',
    icon,
    title,
    titleHTML: markAllHtml(title, q),
    subHTML: sub ? markAllHtml(sub, q) : '',
    kbd,
    run,
  }
}

async function loadList(q: string) {
  const seq = ++loadSeq
  const raw = q.trim()
  const lower = raw.toLowerCase()
  loading.value = true
  if (raw) {
    // 新查询立刻清空旧列表与旧预览，显示「正在搜索」加载态，避免看到过期结果
    items.value = []
    active.value = 0
    clearPreview()
  }
  const out: PItem[] = []
  let totalCount = 0

  if (raw) {
    let hits: SearchHit[] = []
    try {
      const res = await api.search(raw, 20, scope.value)
      hits = res.items || []
      totalCount = res.total || 0
    } catch {
      hits = []
      totalCount = 0
    }
    if (seq !== loadSeq) return
    loading.value = false
    total.value = totalCount
    appliedQuery.value = raw
    hits.slice(0, 20).forEach((hit) => out.push(noteItemFromHit(hit, raw)))
    out.push(
      cmdItem('plus', '新建「' + raw + '」', '作为标题创建', () => newDraftSafe(undefined, raw), raw)
    )
    if ('导入笔记'.includes(lower) || 'import'.includes(lower) || 'onenote'.includes(lower)) {
      out.push(
        cmdItem('import', '导入笔记…', 'OneNote / Markdown / TXT · 默认导入到根目录', () => openImport(), raw)
      )
    }
  } else {
    let recents: NoteMeta[] = []
    try {
      recents = await api.listNotes({ limit: 6 })
    } catch {
      recents = []
    }
    if (seq !== loadSeq) return
    loading.value = false
    total.value = recents.length
    appliedQuery.value = ''
    recentTitles.value = recents
      .slice(0, 3)
      .map((n) => (n.title || '').trim())
      .filter(Boolean)
    recents.slice(0, 6).forEach((n) => out.push(noteItemFromMeta(n, '')))
    out.push(
      cmdItem(
        'plus',
        '新建笔记',
        '落在 ' + displayDir(state.prefs.dir || ROOT_DIR),
        () => newDraftSafe(),
        '',
        'N'
      )
    )
    out.push(
      cmdItem(
        'folder',
        '新建目录',
        '在 ' + displayDir(state.prefs.dir || ROOT_DIR) + ' 下',
        () => openDirInput(),
        ''
      )
    )
    out.push(
      cmdItem('plus', '在根目录新建笔记', '落在 根目录', () => newDraftSafe(ROOT_DIR), '')
    )
    out.push(
      cmdItem(
        'folder',
        '在根目录新建目录',
        '在 根目录 下',
        () => {
          // 把当前选中目录切到根目录，再唤出顶部新建目录输入框（不新增 state 字段）
          state.prefs.dir = ROOT_DIR
          openDirInput()
        },
        ''
      )
    )
    out.push(
      cmdItem(
        'import',
        '导入笔记…',
        'OneNote / Markdown / TXT · 默认导入到根目录',
        () => openImport(),
        ''
      )
    )
    out.push(
      cmdItem('trash', '打开回收站', state.trash.length + ' 篇待清理', () => void showTrash(), '')
    )
    out.push(
      cmdItem(
        'gear',
        '打开设置',
        '外观 / 回收站',
        () => {
          state.settingsOpen = true
        },
        '',
        'Ctrl ,'
      )
    )
    out.push(cmdItem('moon', '切换深色 / 浅色', '', () => toggleTheme(), ''))
  }

  // 列表里没有任何笔记项（查询无命中 / 空库）：清空预览，显示空态占位，别残留上一篇正文
  if (!out.some((it) => it.type === 'note')) clearPreview()
  items.value = out
  active.value = 0
  await nextTick()
  scrollActive()
  if (wantOpen) {
    wantOpen = false
    const hasNote = out.some((it) => it.type === 'note')
    if (raw && !hasNote) {
      toast('没有找到匹配的笔记，换个关键词试试')
    } else {
      const it = items.value[0]
      if (it) {
        close()
        it.run()
      }
    }
  }
}

function scrollActive() {
  const el = listRef.value?.querySelector('.palette-item[data-active="true"]')
  if (el) (el as HTMLElement).scrollIntoView({ block: 'nearest' })
}

function setActive(i: number) {
  if (!items.value.length) return
  const next = Math.max(0, Math.min(i, items.value.length - 1))
  if (next === active.value) return
  active.value = next
  nextTick(scrollActive)
}

function runIndex(i: number) {
  const it = items.value[i]
  if (!it) return
  close()
  it.run()
}

function onQuery() {
  if (debounceTimer) clearTimeout(debounceTimer)
  if (query.value.trim()) {
    // 输入新词立刻进入加载态并清掉旧结果，避免防抖窗口里还显示上一次的列表与预览
    loading.value = true
    items.value = []
    active.value = 0
    clearPreview()
  }
  debounceTimer = setTimeout(() => {
    debounceTimer = undefined
    void loadList(query.value)
  }, 160)
}

async function onKeydown(e: KeyboardEvent) {
  // 中文输入法组合态（候选确认回车）不触发打开 / 移动
  if (e.isComposing) return
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    setActive(active.value + 1)
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    setActive(active.value - 1)
  } else if (e.key === 'Enter') {
    e.preventDefault()
    // 回车始终有响应：防抖 / 请求还没回来时不丢意图，记下待打开，结果到达后自动打开高亮项
    if (debounceTimer) {
      clearTimeout(debounceTimer)
      debounceTimer = undefined
      wantOpen = true
      await loadList(query.value)
      return
    }
    if (loading.value) {
      wantOpen = true
      return
    }
    runIndex(active.value)
  } else if (e.key === 'Escape') {
    e.preventDefault()
    close()
  }
}

function clearQuery() {
  query.value = ''
  active.value = 0
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = undefined
  }
  void loadList('')
  nextTick(() => inputRef.value?.focus())
}

function enterScope(s: SearchScope) {
  if (scope.value === s) return
  scope.value = s
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = undefined
  }
  if (query.value.trim()) void loadList(query.value)
  nextTick(() => inputRef.value?.focus())
}

function applySuggestion(s: string) {
  query.value = s
  active.value = 0
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = undefined
  }
  void loadList(s)
  nextTick(() => inputRef.value?.focus())
}

/* ---------------- 右侧预览 ---------------- */

function cachePut(key: string, note: PreviewNote) {
  if (previewCache.has(key)) previewCache.delete(key)
  previewCache.set(key, note)
  while (previewCache.size > PREVIEW_CACHE_MAX) {
    const first = previewCache.keys().next().value
    if (first === undefined) break
    previewCache.delete(first)
  }
}

/** 在已渲染 DOM 上遍历文本节点，把关键词包进 <mark class="search-hl">（大小写不敏感、不破坏标签结构） */
function highlightTextNodes(root: HTMLElement, q: string): number {
  const needle = q.trim()
  if (!needle) return 0
  const escaped = needle.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const re = new RegExp(escaped, 'gi')
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
    acceptNode(n) {
      const p = (n as Text).parentElement
      if (p && p.closest('.search-hl')) return NodeFilter.FILTER_REJECT
      return NodeFilter.FILTER_ACCEPT
    },
  })
  const nodes: Text[] = []
  let node = walker.nextNode() as Text | null
  while (node) {
    nodes.push(node)
    node = walker.nextNode() as Text | null
  }
  let count = 0
  for (const t of nodes) {
    const text = t.nodeValue || ''
    if (!text) continue
    re.lastIndex = 0
    let last = 0
    let matched = false
    const frag = document.createDocumentFragment()
    let m: RegExpExecArray | null
    while ((m = re.exec(text))) {
      if (!m[0]) {
        re.lastIndex++
        continue
      }
      matched = true
      if (m.index > last) frag.appendChild(document.createTextNode(text.slice(last, m.index)))
      const mark = document.createElement('mark')
      mark.className = 'search-hl'
      mark.textContent = m[0]
      frag.appendChild(mark)
      last = m.index + m[0].length
      count++
    }
    if (!matched) continue
    if (last < text.length) frag.appendChild(document.createTextNode(text.slice(last)))
    t.parentNode?.replaceChild(frag, t)
  }
  return count
}

/** 把第一个命中滚到预览容器可见区（只滚预览容器，不动整页） */
function scrollFirstHit(el: HTMLElement) {
  const mark = el.querySelector('mark.search-hl') as HTMLElement | null
  if (!mark) return
  const mr = mark.getBoundingClientRect()
  const cr = el.getBoundingClientRect()
  const delta = mr.top - cr.top
  if (delta < 0 || delta > cr.height - mr.height) {
    el.scrollTop += delta - cr.height / 2 + mr.height / 2
  }
}

async function loadPreview(id: string, updated: string, q: string) {
  if (!id) return
  const seq = ++previewSeq
  const key = id + '@' + updated
  previewError.value = ''
  let note = previewCache.get(key)
  if (note) {
    // LRU：命中后移到末尾
    previewCache.delete(key)
    previewCache.set(key, note)
  } else {
    previewLoading.value = true
    try {
      const n = await api.getNote(id)
      if (seq !== previewSeq) return
      note = {
        id: n.id,
        title: n.title || '',
        dir: n.dir || ROOT_DIR,
        updated: n.updated || updated,
        content: n.content || '',
      }
      cachePut(key, note)
    } catch (e: any) {
      if (seq !== previewSeq) return
      previewLoading.value = false
      previewError.value = e?.message || '预览加载失败'
      return
    } finally {
      if (seq === previewSeq) previewLoading.value = false
    }
  }
  if (seq !== previewSeq) return
  previewNote.value = note
  previewHtml.value = renderDoc(note.content)
  previewHits.value = 0
  previewKey.value++
  await nextTick()
  if (seq !== previewSeq) return
  const el = prevBodyRef.value
  if (!el) return
  const raw = q.trim()
  if (raw) {
    previewHits.value = highlightTextNodes(el, raw)
    scrollFirstHit(el)
  } else {
    el.scrollTop = 0
  }
}

watch(
  () => state.paletteOpen,
  (open) => {
    if (!open) {
      loadSeq++
      previewSeq++
      wantOpen = false
      if (debounceTimer) clearTimeout(debounceTimer)
      debounceTimer = undefined
      return
    }
    query.value = ''
    appliedQuery.value = ''
    items.value = []
    active.value = 0
    total.value = 0
    scope.value = 'all'
    wantOpen = false
    previewNote.value = null
    previewHtml.value = ''
    previewHits.value = 0
    previewError.value = ''
    previewLoading.value = false
    void loadList('')
    nextTick(() => {
      inputRef.value?.focus()
      scrollActive()
    })
  }
)

watch([activeNoteId, activeUpdated, appliedQuery], ([id, updated, q]) => {
  if (!id) return
  void loadPreview(id, updated, q)
})

onBeforeUnmount(() => {
  if (debounceTimer) clearTimeout(debounceTimer)
  loadSeq++
  previewSeq++
})
</script>

<template>
  <div
    class="overlay"
    id="palette"
    :class="{ open: state.paletteOpen }"
    role="dialog"
    aria-modal="true"
    aria-label="搜索与命令"
    @mousedown.self="close"
  >
    <div class="palette palette-split">
      <div class="palette-body">
        <div class="palette-left">
          <div class="palette-search">
            <svg class="i"><use href="#i-search"></use></svg>
            <input
              ref="inputRef"
              id="paletteInput"
              v-model="query"
              placeholder="搜索标题与正文…"
              autocomplete="off"
              aria-label="搜索"
              role="combobox"
              aria-expanded="true"
              aria-controls="paletteList"
              @input="onQuery"
              @keydown="onKeydown"
            />
            <button
              v-if="query"
              type="button"
              class="palette-clear"
              id="paletteClear"
              title="清空搜索词"
              @click="clearQuery"
            >
              清空
            </button>
            <kbd v-else>esc</kbd>
          </div>
          <div class="palette-scope" role="group" aria-label="搜索范围">
            <button
              v-for="s in SCOPES"
              :key="s.id"
              type="button"
              class="palette-chip"
              :data-scope="s.id"
              :aria-pressed="scope === s.id ? 'true' : 'false'"
              @click="enterScope(s.id)"
            >
              {{ s.label }}
            </button>
            <span class="palette-scope-tip">范围筛选立即生效</span>
          </div>
          <div class="palette-meta" id="paletteMeta">
            <template v-if="loading">
              <span class="palette-loading">正在搜索 <b>{{ query.trim() || '…' }}</b>…</span>
            </template>
            <template v-else-if="appliedQuery">
              <span>找到 <b>{{ total }}</b> 篇</span>
              <span class="sep">·</span>
              <span>显示前 {{ items.filter((x) => x.type === 'note').length }}</span>
            </template>
            <template v-else>
              <span>最近 <b>{{ items.filter((x) => x.type === 'note').length }}</b> 篇</span>
              <span class="sep">·</span>
              <span>{{ items.filter((x) => x.type === 'cmd').length }} 项命令</span>
            </template>
            <span v-if="loading" class="palette-spinner" aria-hidden="true"></span>
          </div>
          <div class="palette-list" id="paletteList" ref="listRef" role="listbox">
            <template v-for="(it, i) in items" :key="i">
              <div v-if="i === 0 || items[i - 1].type !== it.type" class="palette-group">{{ groups[it.type] }}</div>
              <button
                class="palette-item"
                role="option"
                :data-i="i"
                :data-type="it.type"
                :data-note-id="it.noteId || ''"
                :data-active="i === active ? 'true' : 'false'"
                :aria-selected="i === active ? 'true' : 'false'"
                @mouseenter="setActive(i)"
                @click="runIndex(i)"
              >
                <svg class="i"><use :href="'#i-' + it.icon"></use></svg>
                <span class="palette-item__main">
                  <span class="palette-item__t" v-html="it.titleHTML"></span>
                  <span v-if="it.snippetHTML" class="palette-item__snip" v-html="it.snippetHTML"></span>
                  <span v-if="it.subHTML" class="palette-item__s" v-html="it.subHTML"></span>
                </span>
                <span v-if="it.kbd" class="palette-item__k">{{ it.kbd }}</span>
              </button>
            </template>
            <div v-if="noNotes && appliedQuery && !loading" class="palette-empty" data-empty="no-hits">
              <b>没有找到「{{ appliedQuery }}」</b>
              <span class="palette-empty-sub">换个关键词试试，或切换搜索范围（标题 / 正文）。</span>
              <span class="palette-sugg">
                <button
                  v-for="s in suggestions"
                  :key="s"
                  type="button"
                  class="palette-chip"
                  @click="applySuggestion(s)"
                >
                  {{ s }}
                </button>
              </span>
            </div>
            <div v-if="!items.length && !loading" class="palette-empty">没找到。换个词，或者直接新建。</div>
          </div>
        </div>

        <div class="palette-preview" id="palettePreview">
          <template v-if="previewNote">
            <div class="pv-head">
              <div class="pv-title" id="previewTitle" v-html="previewTitleHTML"></div>
              <div class="pv-meta">
                <span class="pv-dir" id="previewDir" v-html="previewDirHTML"></span>
                <span class="pv-time">{{ when(previewNote.updated) }}</span>
                <span v-if="appliedQuery" class="pv-hits" id="previewHits">正文命中 {{ previewHits }} 处</span>
              </div>
            </div>
            <div
              :key="previewKey"
              ref="prevBodyRef"
              class="pv-body md"
              id="previewBody"
              v-html="previewHtml"
            ></div>
          </template>
          <div v-else-if="previewError" class="pv-empty">{{ previewError }}</div>
          <div v-else class="pv-empty">{{ previewLoading ? '加载预览…' : '选中一篇笔记查看正文预览' }}</div>
        </div>
      </div>
      <div class="palette-foot">
        <span>↑↓ 选择</span><span>↵ 打开</span><span>esc 关闭</span>
        <span class="palette-enter-ok">回车始终可用</span>
      </div>
    </div>
  </div>
</template>
