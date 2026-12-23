<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { api } from '../api'
import {
  newDraft,
  openDirInput,
  openImport,
  openNote,
  selectTag,
  showTrash,
  state,
  toast,
  toggleTheme,
} from '../state'
import type { NoteMeta, SearchHit } from '../types'
import { escHTML, when } from '../lib/utils'

interface PItem {
  type: 'note' | 'tag' | 'cmd'
  icon: string
  title: string
  sub?: string
  kbd?: string
  run: () => void
}

const query = ref('')
const items = ref<PItem[]>([])
const active = ref(0)
const inputRef = ref<HTMLInputElement | null>(null)
const listRef = ref<HTMLElement | null>(null)
let loadSeq = 0

const groups: Record<string, string> = { note: '笔记', tag: '标签', cmd: '命令' }

function close() {
  state.paletteOpen = false
}

function markHit(text: string, q: string): string {
  const safe = escHTML(text || '')
  const raw = (q || '').trim()
  if (!raw) return safe
  const needle = escHTML(raw).toLowerCase()
  const i = safe.toLowerCase().indexOf(needle)
  if (i < 0) return safe
  return (
    safe.slice(0, i) + '<mark>' + safe.slice(i, i + needle.length) + '</mark>' + safe.slice(i + needle.length)
  )
}

function openNoteSafe(id: string) {
  state.railOpen = false
  openNote(id).catch((e: any) => toast('打开失败：' + (e?.message || e)))
}

function newDraftSafe(dir?: string, initial?: string) {
  state.railOpen = false
  newDraft(dir, initial).catch((e: any) => toast('新建失败：' + (e?.message || e)))
}

async function load(q: string) {
  const seq = ++loadSeq
  const raw = q.trim()
  const lower = raw.toLowerCase()
  const out: PItem[] = []

  if (raw) {
    let hits: SearchHit[] = []
    try {
      hits = await api.search(raw, 6)
    } catch {
      hits = []
    }
    if (seq !== loadSeq) return
    hits.slice(0, 6).forEach((hit) => {
      out.push({
        type: 'note',
        icon: 'file',
        title: hit.title || '无标题',
        sub: (hit.dir || 'inbox') + ' · ' + when(hit.updated),
        run: () => openNoteSafe(hit.id),
      })
    })
    state.tags
      .filter((t) => t.tag.toLowerCase().includes(lower))
      .slice(0, 3)
      .forEach((t) => {
        out.push({
          type: 'tag',
          icon: 'tag',
          title: '#' + t.tag,
          sub: t.count + ' 篇笔记',
          run: () => {
            state.view = 'editor'
            selectTag(t.tag)
          },
        })
      })
    if ('导入笔记'.includes(lower) || 'import'.includes(lower) || 'onenote'.includes(lower)) {
      out.push({
        type: 'cmd',
        icon: 'import',
        title: '导入笔记…',
        sub: 'OneNote / Markdown / TXT',
        run: () => openImport(),
      })
    }
    out.push({
      type: 'cmd',
      icon: 'plus',
      title: '新建「' + raw + '」',
      sub: '作为标题创建',
      run: () => newDraftSafe(undefined, raw),
    })
  } else {
    let recents: NoteMeta[] = []
    try {
      recents = await api.listNotes({ limit: 5 })
    } catch {
      recents = []
    }
    if (seq !== loadSeq) return
    recents.slice(0, 5).forEach((n) => {
      out.push({
        type: 'note',
        icon: 'file',
        title: n.title || '无标题',
        sub: (n.dir || 'inbox') + ' · ' + when(n.updated),
        run: () => openNoteSafe(n.id),
      })
    })
    out.push({
      type: 'cmd',
      icon: 'plus',
      title: '新建笔记',
      sub: '落在 ' + (state.prefs.dir || 'inbox'),
      kbd: 'N',
      run: () => newDraftSafe(),
    })
    out.push({
      type: 'cmd',
      icon: 'folder',
      title: '新建目录',
      sub: '在 ' + (state.prefs.dir || 'inbox') + ' 下',
      run: () => openDirInput(),
    })
    out.push({
      type: 'cmd',
      icon: 'import',
      title: '导入笔记…',
      sub: 'OneNote / Markdown / TXT · 导入到 ' + (state.prefs.dir || 'inbox'),
      run: () => openImport(),
    })
    out.push({
      type: 'cmd',
      icon: 'trash',
      title: '打开回收站',
      sub: state.trash.length + ' 篇待清理',
      run: () => {
        void showTrash()
      },
    })
    out.push({
      type: 'cmd',
      icon: 'gear',
      title: '打开设置',
      sub: '外观 / 回收站',
      kbd: 'Ctrl ,',
      run: () => {
        state.settingsOpen = true
      },
    })
    out.push({
      type: 'cmd',
      icon: 'moon',
      title: '切换深色 / 浅色',
      sub: '',
      run: () => toggleTheme(),
    })
  }

  items.value = out
  active.value = 0
  await nextTick()
  scrollActive()
}

function scrollActive() {
  const el = listRef.value?.querySelector('.palette-item[data-active="true"]')
  if (el) (el as HTMLElement).scrollIntoView({ block: 'nearest' })
}

function setActive(i: number) {
  if (!items.value.length) return
  active.value = Math.max(0, Math.min(i, items.value.length - 1))
  nextTick(scrollActive)
}

function runIndex(i: number) {
  const it = items.value[i]
  if (!it) return
  close()
  it.run()
}

function onQuery() {
  void load(query.value)
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    setActive(active.value + 1)
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    setActive(active.value - 1)
  } else if (e.key === 'Enter') {
    e.preventDefault()
    runIndex(active.value)
  }
}

watch(
  () => state.paletteOpen,
  (open) => {
    if (!open) {
      loadSeq++
      return
    }
    query.value = ''
    items.value = []
    active.value = 0
    void load('')
    nextTick(() => {
      inputRef.value?.focus()
      scrollActive()
    })
  }
)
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
    <div class="palette">
      <div class="palette-search">
        <svg class="i"><use href="#i-search"></use></svg>
        <input
          ref="inputRef"
          id="paletteInput"
          v-model="query"
          placeholder="搜索标题、正文、#标签，或输入命令…"
          autocomplete="off"
          aria-label="搜索"
          role="combobox"
          aria-expanded="true"
          aria-controls="paletteList"
          @input="onQuery"
          @keydown="onKeydown"
        />
        <kbd>esc</kbd>
      </div>
      <div class="palette-list" id="paletteList" ref="listRef" role="listbox">
        <div v-if="!items.length" class="palette-empty">没找到。换个词，或者直接新建。</div>
        <template v-for="(it, i) in items" :key="i">
          <div v-if="i === 0 || items[i - 1].type !== it.type" class="palette-group">{{ groups[it.type] }}</div>
          <button
            class="palette-item"
            role="option"
            :data-i="i"
            :data-active="i === active ? 'true' : 'false'"
            @mouseenter="setActive(i)"
            @click="runIndex(i)"
          >
            <svg class="i"><use :href="'#i-' + it.icon"></use></svg>
            <span class="palette-item__main">
              <span class="palette-item__t" v-html="markHit(it.title, query)"></span>
              <span v-if="it.sub" class="palette-item__s" v-html="markHit(it.sub, query)"></span>
            </span>
            <span v-if="it.kbd" class="palette-item__k">{{ it.kbd }}</span>
          </button>
        </template>
      </div>
      <div class="palette-foot">
        <span>↑↓ 选择</span><span>↵ 打开</span><span>esc 关闭</span>
      </div>
    </div>
  </div>
</template>
