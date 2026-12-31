<script setup lang="ts">
import { computed } from 'vue'
import {
  backFromTrash,
  editor,
  newDraft,
  persistPrefs,
  printNote,
  saveNow,
  state,
  toast,
  toggleSource,
} from '../state'
import EditorToolbar from './EditorToolbar.vue'
import { isMobile } from '../lib/viewport'
import type { MdAction, TableSize } from './editor/commands'

const hasNote = computed(() => state.view === 'editor' && !!state.note)
const saveTitle = computed(() => `每 ${state.prefs.autosaveMin} 分钟自动保存，光标离开编辑器时立即保存`)

// 静默锁定（只读）态：打开已有笔记未解锁时，保存按钮显示「只读」；源码模式下直接可编辑，不算只读
const readOnly = computed(() => state.editorLocked && !state.sourceMode)

// 保存按钮文案随状态切换；宽度由 CSS min-width 固定，避免顶栏工具条左右跳
const saveLabel = computed(() => {
  if (readOnly.value) return '只读'
  switch (state.saveState) {
    case 'dirty':
      return '保存'
    case 'saving':
      return '保存中…'
    case 'empty':
      return '空笔记'
    default:
      return '已保存'
  }
})
const saveStateAttr = computed(() => (readOnly.value ? 'readonly' : state.saveState))
const saveTip = computed(() => {
  if (readOnly.value) return '只读 · 点击正文或此处进入编辑'
  if (state.saveState === 'dirty') return '有未保存改动，点击立即保存'
  if (state.saveState === 'saving') return '正在保存…'
  if (state.saveState === 'empty') return '空笔记 · 不会保存'
  return `${state.saveText}，点击可手动保存；${saveTitle.value}`
})

function onNew() {
  newDraft().catch((e: any) => toast('新建失败：' + (e?.message || e)))
}

function onAction(kind: MdAction, arg?: TableSize) {
  editor()?.runAction(kind, arg)
}

function onSave() {
  // 只读态点保存按钮 = 解锁（不再做无意义的保存），按钮随即变回「已保存」
  if (readOnly.value) {
    editor()?.unlock()
    return
  }
  void saveNow()
}

function onToggleSource() {
  void toggleSource()
}

function onPrint() {
  void printNote()
}

/** 侧栏开关：桌面端折叠 / 展开侧栏（记忆状态）；窄屏开关抽屉 */
function toggleRail() {
  if (isMobile.value) {
    state.railOpen = !state.railOpen
    return
  }
  state.prefs.railCollapsed = !state.prefs.railCollapsed
  persistPrefs()
}

const railToggleLabel = computed(() => {
  if (isMobile.value) return state.railOpen ? '收起目录' : '打开目录'
  return state.prefs.railCollapsed ? '展开侧栏' : '收起侧栏'
})
</script>

<template>
  <header class="topbar" id="topbar">
    <button
      class="icon-btn"
      id="railToggle"
      :title="railToggleLabel"
      :aria-label="railToggleLabel"
      :aria-expanded="isMobile ? (state.railOpen ? 'true' : 'false') : state.prefs.railCollapsed ? 'false' : 'true'"
      @click="toggleRail"
    >
      <svg class="i"><use href="#i-menu"></use></svg>
    </button>

    <div class="grow"></div>

    <!-- 手机端：不给 Markdown 工具条（要留出顶栏宽度，编辑入口改由「点一行解锁」承担） -->
    <EditorToolbar v-if="!isMobile" :hidden="!hasNote || state.sourceMode" @action="onAction" />

    <div class="grow"></div>

    <button
      v-if="hasNote"
      type="button"
      class="save-btn"
      id="saveState"
      :data-state="saveStateAttr"
      :title="saveTip"
      :aria-label="saveTip"
      aria-live="polite"
      @mousedown.prevent
      @click="onSave"
    >
      <span class="dot" aria-hidden="true"></span>
      <span class="spin" aria-hidden="true"></span>
      <span id="saveText">{{ saveLabel }}</span>
    </button>

    <div class="actions" id="actions">
      <button class="icon-btn topbar-new" id="newBtnTop" title="新建笔记（N）" aria-label="新建笔记" @click="onNew">
        <svg class="i"><use href="#i-plus"></use></svg>
      </button>
      <span id="noteActions" :hidden="!hasNote">
        <button class="icon-btn" id="printBtn" title="打印" aria-label="打印" @click="onPrint">
          <svg class="i"><use href="#i-print"></use></svg>
        </button>
        <button
          v-if="!isMobile"
          class="icon-btn"
          :class="{ 'is-on': state.sourceMode }"
          id="sourceBtn"
          title="源码模式（Ctrl+E）"
          aria-label="源码模式"
          :aria-pressed="state.sourceMode ? 'true' : 'false'"
          @click="onToggleSource"
        >
          <svg class="i"><use href="#i-code"></use></svg>
        </button>
      </span>
      <button class="back-btn" id="trashBack" aria-label="返回笔记" @click="backFromTrash()">
        <svg class="i" style="width: 12px; height: 12px; transform: rotate(90deg)"><use href="#i-chev"></use></svg>
        返回笔记
      </button>
    </div>
  </header>
</template>
