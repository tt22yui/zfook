<script setup lang="ts">
import { computed } from 'vue'
import {
  closeNoteCtx,
  deleteNoteById,
  duplicateNote,
  openImport,
  requestDeleteDir,
  startNewDir,
  startRenameDir,
  state,
} from '../state'

// 菜单高度：笔记两条 86；目录三条 + 分隔线约 118
const pos = computed(() => {
  const m = state.ctxMenu
  const w = 160
  const h = m.kind === 'dir' ? 150 : 86
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1024
  const vh = typeof window !== 'undefined' ? window.innerHeight : 768
  return {
    left: Math.max(6, Math.min(m.x, vw - w - 6)) + 'px',
    top: Math.max(6, Math.min(m.y, vh - h - 6)) + 'px',
  }
})

function onCopy() {
  const m = state.ctxMenu
  closeNoteCtx()
  void duplicateNote(m.id, m.dir)
}

function onDelete() {
  const m = state.ctxMenu
  closeNoteCtx()
  void deleteNoteById(m.id)
}

function onDirAdd() {
  const p = state.ctxMenu.path
  closeNoteCtx()
  if (p) startNewDir(p)
}

function onDirRename() {
  const m = state.ctxMenu
  closeNoteCtx()
  if (m.path && !m.isRoot) startRenameDir(m.path)
}

function onDirImport() {
  const p = state.ctxMenu.path
  closeNoteCtx()
  if (p) openImport(p)
}

function onDirDelete() {
  const m = state.ctxMenu
  closeNoteCtx()
  if (m.path && !m.isRoot) void requestDeleteDir(m.path)
}
</script>

<template>
  <div
    v-if="state.ctxMenu.show"
    id="noteCtx"
    class="ctx-menu"
    role="menu"
    :aria-label="state.ctxMenu.kind === 'dir' ? '目录操作' : '笔记操作'"
    :data-kind="state.ctxMenu.kind"
    :style="pos"
    @mousedown.prevent
    @contextmenu.prevent
  >
    <template v-if="state.ctxMenu.kind === 'dir'">
      <button class="ctx-item" role="menuitem" data-act="new-subdir" @click="onDirAdd">
        <svg class="i"><use href="#i-plus"></use></svg>
        <span>新建子目录</span>
      </button>
      <button
        class="ctx-item"
        role="menuitem"
        data-act="rename"
        :disabled="state.ctxMenu.isRoot"
        :title="state.ctxMenu.isRoot ? '根目录不支持重命名' : undefined"
        @click="onDirRename"
      >
        <svg class="i"><use href="#i-edit"></use></svg>
        <span>重命名</span>
      </button>
      <button class="ctx-item" role="menuitem" data-act="import" @click="onDirImport">
        <svg class="i"><use href="#i-import"></use></svg>
        <span>导入到此处…</span>
      </button>
      <div class="ctx-sep"></div>
      <button
        class="ctx-item danger"
        role="menuitem"
        data-act="delete"
        :disabled="state.ctxMenu.isRoot"
        :title="state.ctxMenu.isRoot ? '根目录不支持删除' : undefined"
        @click="onDirDelete"
      >
        <svg class="i"><use href="#i-trash"></use></svg>
        <span>删除</span>
      </button>
    </template>
    <template v-else>
      <button class="ctx-item" role="menuitem" data-act="copy" @click="onCopy">
        <svg class="i"><use href="#i-copy"></use></svg>
        <span>复制</span>
      </button>
      <div class="ctx-sep"></div>
      <button class="ctx-item danger" role="menuitem" data-act="delete" @click="onDelete">
        <svg class="i"><use href="#i-trash"></use></svg>
        <span>删除</span>
      </button>
    </template>
  </div>
</template>
