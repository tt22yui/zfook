<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import type { ComponentPublicInstance } from 'vue'
import {
  closeNoteCtx,
  deleteNoteById,
  duplicateNote,
  openImport,
  requestDeleteDir,
  setDirColor,
  startNewDir,
  startRenameDir,
  state,
} from '../state'

const menuRef = ref<HTMLElement | null>(null)
const size = reactive({ w: 0, h: 0 })

// 菜单尺寸测量后夹取在视口内（目录菜单内容多：主操作 + 10 色点 + 自定义 + 复选 + 清除）
const pos = computed(() => {
  const m = state.ctxMenu
  const w = size.w || (m.kind === 'dir' ? 232 : 160)
  const h = size.h || (m.kind === 'dir' ? 420 : 86)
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

/* ---------------- 目录颜色 ---------------- */

/** 预设 10 色（低饱和，暗 / 亮主题都协调） */
const DIR_COLORS: { hex: string; name: string }[] = [
  { hex: '#C8A25A', name: '琥珀' },
  { hex: '#C98A76', name: '陶土' },
  { hex: '#A3A46A', name: '苔绿' },
  { hex: '#8FA97A', name: '鼠尾草' },
  { hex: '#6FA9A4', name: '青瓷' },
  { hex: '#7C8FC4', name: '钴蓝' },
  { hex: '#A78BB0', name: '藕紫' },
  { hex: '#C79BA6', name: '豆沙' },
  { hex: '#B7A48A', name: '沙褐' },
  { hex: '#8B929B', name: '石灰' },
]

const customOpen = ref(false)
const hexInput = ref('#')
const hexError = ref('')
let hexInputEl: HTMLInputElement | null = null

function setHexInput(el: Element | ComponentPublicInstance | null) {
  hexInputEl = el instanceof HTMLInputElement ? el : null
}

const currentColor = computed(() => (state.ctxMenu.color || '').toLowerCase())
const isRecursive = computed({
  get: () => state.ctxMenu.dirRecursive,
  set: (v: boolean) => {
    state.ctxMenu.dirRecursive = v
  },
})

function sameColor(a: string, b: string): boolean {
  return a.toLowerCase() === b.toLowerCase()
}

async function pickColor(hex: string) {
  const p = state.ctxMenu.path
  if (!p) return
  hexError.value = ''
  const norm = await setDirColor(p, hex, isRecursive.value)
  if (norm !== null) hexInput.value = norm || '#'
}

function toggleCustom() {
  customOpen.value = !customOpen.value
  hexError.value = ''
  if (customOpen.value) {
    hexInput.value = currentColor.value || '#'
    nextTick(() => {
      hexInputEl?.focus()
      hexInputEl?.select()
    })
  }
  nextTick(measure)
}

/** 合法 hex：#RGB 或 #RRGGBB（后端会再校验并归一成 #rrggbb 小写） */
function validHex(v: string): boolean {
  return /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/.test(v.trim())
}

async function applyCustom() {
  const p = state.ctxMenu.path
  if (!p) return
  const v = hexInput.value.trim()
  if (!validHex(v)) {
    hexError.value = '请输入 #RGB 或 #RRGGBB'
    hexInputEl?.focus()
    return
  }
  hexError.value = ''
  const norm = await setDirColor(p, v, isRecursive.value)
  if (norm === null) {
    hexError.value = '保存失败，请重试'
    return
  }
  hexInput.value = norm || '#'
}

async function clearColor() {
  const p = state.ctxMenu.path
  if (!p) return
  hexError.value = ''
  const norm = await setDirColor(p, '', isRecursive.value)
  if (norm !== null) hexInput.value = '#'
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

/* ---------------- 打开时重置局部状态 + 重新测量 ---------------- */

watch(
  () => [state.ctxMenu.show, state.ctxMenu.path, state.ctxMenu.kind],
  () => {
    if (!state.ctxMenu.show) return
    customOpen.value = false
    hexInput.value = currentColor.value || '#'
    hexError.value = ''
    nextTick(measure)
  }
)

watch(currentColor, (v) => {
  if (!customOpen.value) hexInput.value = v || '#'
})

watch(customOpen, () => nextTick(measure))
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
      <button class="ctx-item" role="menuitem" data-act="import" @mousedown.prevent @click="onDirImport">
        <svg class="i"><use href="#i-import"></use></svg>
        <span>导入到此处…</span>
      </button>
      <div class="ctx-sep"></div>

      <!-- 目录颜色（交互 B：菜单内嵌 10 色点 + 自定义 hex + 应用到子目录 + 清除） -->
      <div class="ctx-colors" data-act="color">
        <div class="ctx-col-lab">
          <span>目录颜色</span>
          <code v-if="currentColor">{{ currentColor }}</code>
          <span v-else class="ctx-col-def">默认</span>
        </div>
        <div class="ctx-sw-grid" role="group" aria-label="预设颜色">
          <button
            v-for="c in DIR_COLORS"
            :key="c.hex"
            type="button"
            class="ctx-sw"
            :style="'--c:' + c.hex"
            :data-color="c.hex"
            :title="c.name + ' ' + c.hex"
            :aria-label="c.name + ' ' + c.hex"
            :aria-pressed="sameColor(currentColor, c.hex) ? 'true' : 'false'"
            @mousedown.prevent
            @click="pickColor(c.hex)"
          ></button>
        </div>
        <button
          class="ctx-col-btn"
          type="button"
          data-act="color-custom"
          :aria-expanded="customOpen ? 'true' : 'false'"
          @mousedown.prevent
          @click="toggleCustom"
        >
          <svg class="i"><use href="#i-edit"></use></svg>
          <span>自定义…</span>
        </button>
        <div v-if="customOpen" class="ctx-hex-row">
          <input
            :ref="setHexInput"
            class="ctx-hex"
            data-dir-color-hex
            type="text"
            v-model="hexInput"
            maxlength="7"
            placeholder="#RRGGBB"
            spellcheck="false"
            autocomplete="off"
            aria-label="自定义颜色 hex"
            @keydown.enter.prevent="applyCustom"
            @input="hexError = ''"
          />
          <button
            class="ctx-hex-apply"
            type="button"
            data-act="color-apply"
            @mousedown.prevent
            @click="applyCustom"
          >
            应用
          </button>
        </div>
        <div v-if="hexError" class="ctx-hex-err" role="alert">{{ hexError }}</div>
        <label class="ctx-sub-row">
          <input type="checkbox" data-dir-color-sub v-model="isRecursive" />
          <span>应用到子目录</span>
        </label>
        <button
          class="ctx-col-clear"
          type="button"
          data-act="color-clear"
          :disabled="!currentColor && !isRecursive"
          @mousedown.prevent
          @click="clearColor"
        >
          清除颜色
        </button>
      </div>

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
