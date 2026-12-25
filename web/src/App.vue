<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, watchEffect } from 'vue'
import {
  closeConfirm,
  closeNoteCtx,
  flushOnLeave,
  newDraft,
  saveNow,
  state,
  toast,
  toggleSource,
} from './state'
import { useViewportWatch } from './lib/viewport'
import { deriveTitle } from './lib/utils'
import Rail from './components/Rail.vue'
import Topbar from './components/Topbar.vue'
import Editor from './components/Editor.vue'
import TrashView from './components/TrashView.vue'
import CommandPalette from './components/CommandPalette.vue'
import SettingsPop from './components/SettingsPop.vue'
import DirPop from './components/DirPop.vue'
import AboutSheet from './components/AboutSheet.vue'
import ConfirmDialog from './components/ConfirmDialog.vue'
import ToastBar from './components/ToastBar.vue'
import ContextMenu from './components/ContextMenu.vue'
import ImportDialog from './components/ImportDialog.vue'

const showEmpty = computed(() => state.ready && state.view === 'editor' && !state.note)

// 手机 / 窄屏断点：全应用只在这里挂一个监听器，isMobile 变了 Topbar 与 Editor 会各自响应
useViewportWatch()

watchEffect(() => {
  document.body.classList.toggle('view-trash', state.view === 'trash')
  document.body.classList.toggle('rail-open', state.railOpen)
})

// 网页标题（浏览器标签页）：显示当前笔记标题；无笔记 / 回收站时回到默认标题
const DEFAULT_DOC_TITLE = '泽波笔记 · zfook'
watchEffect(() => {
  const n = state.note
  if (!n || state.view !== 'editor') {
    document.title = DEFAULT_DOC_TITLE
    return
  }
  const content = n.content || ''
  const title = (n.title || '').trim() || (content.trim() ? deriveTitle(content) : '')
  document.title = title ? `${title} · 泽波笔记` : DEFAULT_DOC_TITLE
})

function onNew() {
  newDraft().catch((e: any) => toast('新建失败：' + (e?.message || e)))
}

function onKeydown(e: KeyboardEvent) {
  const target = e.target as HTMLElement | null
  const tag = (target?.tagName || '').toLowerCase()
  const typing = tag === 'input' || tag === 'textarea' || !!target?.isContentEditable
  const mod = e.ctrlKey || e.metaKey

  if (e.key === 'Escape') {
    if (state.ctxMenu.show) {
      closeNoteCtx()
      return
    }
    if (state.confirm.show) {
      closeConfirm()
      return
    }
    if (state.aboutOpen) {
      state.aboutOpen = false
      return
    }
    if (state.paletteOpen) {
      state.paletteOpen = false
      return
    }
    if (state.importOpen) {
      state.importOpen = false
      return
    }
    if (state.dirPopOpen) {
      state.dirPopOpen = false
      return
    }
    if (state.settingsOpen) {
      state.settingsOpen = false
      return
    }
    state.railOpen = false
    return
  }
  if (mod && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    state.paletteOpen = true
    return
  }
  if (mod && e.key === ',') {
    e.preventDefault()
    state.settingsOpen = !state.settingsOpen
    return
  }
  if (mod && e.key.toLowerCase() === 's') {
    e.preventDefault()
    void saveNow()
    return
  }
  if (mod && e.key.toLowerCase() === 'e') {
    e.preventDefault()
    void toggleSource()
    return
  }
  // 单键 N 新建：只在没有打开笔记时生效（回收站 / 空视图）。
  // 打开笔记时（包括锁定只读、焦点在 body）按 N 不应突然新建草稿把当前画面顶掉。
  if (!typing && !mod && e.key.toLowerCase() === 'n' && (state.view !== 'editor' || !state.note)) {
    e.preventDefault()
    onNew()
  }
}

function onMousedown(e: MouseEvent) {
  const t = e.target as HTMLElement | null
  if (!t) return
  if (state.settingsOpen && !t.closest('#setPop') && !t.closest('#setBtn')) {
    state.settingsOpen = false
  }
  if (state.dirPopOpen && !t.closest('#dirPop') && !t.closest('#dirPick')) {
    state.dirPopOpen = false
  }
  if (state.ctxMenu.show && !t.closest('#noteCtx')) closeNoteCtx()
}

function onScroll() {
  if (state.ctxMenu.show) closeNoteCtx()
}

function onBeforeUnload() {
  flushOnLeave(true)
}

function onPageHide() {
  flushOnLeave(true)
}

function onVisibilityChange() {
  if (document.hidden) flushOnLeave(true)
}

onMounted(() => {
  document.addEventListener('keydown', onKeydown)
  document.addEventListener('mousedown', onMousedown)
  window.addEventListener('beforeunload', onBeforeUnload)
  window.addEventListener('pagehide', onPageHide)
  window.addEventListener('scroll', onScroll, true)
  window.addEventListener('resize', onScroll)
  document.addEventListener('visibilitychange', onVisibilityChange)
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown)
  document.removeEventListener('mousedown', onMousedown)
  window.removeEventListener('beforeunload', onBeforeUnload)
  window.removeEventListener('pagehide', onPageHide)
  window.removeEventListener('scroll', onScroll, true)
  window.removeEventListener('resize', onScroll)
  document.removeEventListener('visibilitychange', onVisibilityChange)
})
</script>

<template>
  <div id="shell">
    <div class="rail-scrim" @click="state.railOpen = false"></div>
    <Rail />
    <main id="main">
      <Topbar />
      <Editor />
      <TrashView />
      <div class="empty-view" :hidden="!showEmpty">
        <div>
          <h2>没有打开任何笔记</h2>
          <p>选一篇笔记，或者新开一页。</p>
          <div class="keys">
            <span>N 新建</span><span>Ctrl K 搜索</span>
          </div>
        </div>
      </div>
    </main>
  </div>
  <CommandPalette />
  <SettingsPop />
  <DirPop />
  <AboutSheet />
  <ConfirmDialog />
  <ContextMenu />
  <ImportDialog />
  <ToastBar />
  <div id="printDoc" class="md" aria-hidden="true" v-html="state.printHTML"></div>
</template>
