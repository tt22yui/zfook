<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import {
  closeNoteCtx,
  deleteNoteById,
  duplicateNote,
  requestDeleteDir,
  startNewDir,
  startRenameDir,
  state,
} from '../state'

const menuRef = ref<HTMLElement | null>(null)
const size = reactive({ w: 0, h: 0 })

// 菜单尺寸测量后夹取在视口内
const pos = computed(() => {
  const m = state.ctxMenu
  const w = size.w || (m.kind === 'dir' ? 176 : 136)
  const h = size.h || (m.kind === 'dir' ? 166 : 86)
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1024
  const vh = typeof window !== 'undefined' ? window.innerHeight : 768
  return {
    left: Math.max(6, Math.min(m.x, vw - w - 6)) + 'px',
    top: Math.max(6, Math.min(m.y, vh - h - 6)) + 'px',
  }
})

function measure() {
  const el = menuRef.value
  if (!el) return
  size.w = el.offsetWidth
  size.h = el.offsetHeight
}

/* ---------------- 笔记 / 目录操作 ---------------- */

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

function onDirDelete() {
  const m = state.ctxMenu
  closeNoteCtx()
  if (m.path && !m.isRoot) void requestDeleteDir(m.path)
}

watch(
  () => [state.ctxMenu.show, state.ctxMenu.path, state.ctxMenu.kind],
  () => {
    if (!state.ctxMenu.show) return
    nextTick(measure)
  }
)
</script>

<template>
  <div
    v-if="state.ctxMenu.show"
    ref="menuRef"
    id="noteCtx"
    class="ctx-menu"
    :class="{ 'ctx-dir': state.ctxMenu.kind === 'dir' }"
    role="menu"
    :aria-label="state.ctxMenu.kind === 'dir' ? '目录操作' : '笔记操作'"
    :data-kind="state.ctxMenu.kind"
    :style="pos"
    @mousedown.stop
    @contextmenu.prevent
  >
    <template v-if="state.ctxMenu.kind === 'dir'">
      <button class="ctx-item" role="menuitem" data-act="new-subdir" @mousedown.prevent @click="onDirAdd">
        <svg class="i"><use href="#i-plus"></use></svg>
        <span>新建子目录</span>
      </button>
      <button
        class="ctx-item"
        role="menuitem"
        data-act="rename"
        :disabled="state.ctxMenu.isRoot"
        :title="state.ctxMenu.isRoot ? '根目录不支持重命名' : undefined"
        @mousedown.prevent
        @click="onDirRename"
      >
        <svg class="i"><use href="#i-edit"></use></svg>
        <span>重命名</span>
      </button>
      <div class="ctx-sep"></div>
      <button
        class="ctx-item danger"
        role="menuitem"
        data-act="delete"
        :disabled="state.ctxMenu.isRoot"
        :title="state.ctxMenu.isRoot ? '根目录不支持删除' : '删除目录，其中的笔记移入回收站'"
        @mousedown.prevent
        @click="onDirDelete"
      >
        <svg class="i"><use href="#i-trash"></use></svg>
        <span>删除</span>
      </button>
    </template>
    <template v-else>
      <button class="ctx-item" role="menuitem" data-act="copy" @mousedown.prevent @click="onCopy">
        <svg class="i"><use href="#i-copy"></use></svg>
        <span>复制</span>
      </button>
      <div class="ctx-sep"></div>
      <button class="ctx-item danger" role="menuitem" data-act="delete" @mousedown.prevent @click="onDelete">
        <svg class="i"><use href="#i-trash"></use></svg>
        <span>删除</span>
      </button>
    </template>
  </div>
</template>
