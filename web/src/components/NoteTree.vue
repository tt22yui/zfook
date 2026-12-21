<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import type { ComponentPublicInstance } from 'vue'
import {
  cancelNewDir,
  cancelRenameDir,
  createDir,
  moveDirTo,
  moveNoteTo,
  openDirCtx,
  openNote,
  openNoteCtx,
  renameDir,
  selectDir,
  startNewDir,
  state,
  toast,
  toggleDir,
} from '../state'
import type { NoteMeta, TreeNode } from '../types'
import { when } from '../lib/utils'
import { drag, resetDrag } from '../lib/drag'

const props = withDefaults(defineProps<{ nodes: TreeNode[]; depth?: number }>(), { depth: 0 })

const reorderable = computed(() => !state.prefs.tag && !state.railSearch.trim())

function isOpen(node: TreeNode): boolean {
  return !state.prefs.collapsed[node.path]
}

function dirSelected(path: string): boolean {
  return state.prefs.dir === path && !state.selected && state.view !== 'trash'
}

function openRow(id: string) {
  state.railOpen = false
  openNote(id).catch((e: any) => toast('打开失败：' + (e?.message || e)))
}

/* ---------------- 就地新建子目录 ---------------- */

const newDirName = ref('')
const newDirInput = ref<HTMLInputElement | null>(null)

/** 该路径是否由当前组件实例渲染（递归组件里只有命中 parent 的那一层渲染输入框） */
function ownsDir(path: string | null): boolean {
  return !!path && props.nodes.some((n) => n.path === path)
}

// ref 放在 v-for 里会变成数组，这里用函数式 ref 拿到单个元素
function setNewDirInput(el: Element | ComponentPublicInstance | null) {
  newDirInput.value = el instanceof HTMLInputElement ? el : null
}

watch(
  () => state.newDirParent,
  (p) => {
    if (!ownsDir(p)) return
    newDirName.value = ''
    nextTick(() => newDirInput.value?.focus())
  },
  { immediate: true }
)

/** 点目录行上的 + 号：展开该目录并在其内容第一行就地出现子目录输入行 */
function startSubdir(path: string) {
  if (state.newDirParent === path) {
    // 已经在新建：再点一次只重新聚焦输入框
    newDirName.value = ''
    nextTick(() => newDirInput.value?.focus())
    return
  }
  startNewDir(path)
}

/** 提交 / 取消子目录输入行；进入时先同步清掉 state.newDirParent，避免 blur 与 Enter 重复提交 */
function finishNewDir(ok: boolean) {
  const parent = state.newDirParent
  if (!ownsDir(parent)) return
  const v = newDirName.value.trim().replace(/^\/+|\/+$/g, '')
  newDirName.value = ''
  cancelNewDir()
  if (!ok || !v || !parent) return
  void createDir(v, parent)
}

function isRootPath(p: string): boolean {
  return p === 'inbox' || p === 'notes'
}

/* ---------------- 目录就地重命名 ---------------- */

const renameName = ref('')
const renameError = ref('')
const renameInput = ref<HTMLInputElement | null>(null)

function setRenameInput(el: Element | ComponentPublicInstance | null) {
  renameInput.value = el instanceof HTMLInputElement ? el : null
}

watch(
  () => state.renamingDir,
  (p) => {
    if (!ownsDir(p)) return
    const node = props.nodes.find((n) => n.path === p)
    renameName.value = node?.name || ''
    renameError.value = ''
    nextTick(() => {
      renameInput.value?.focus()
      renameInput.value?.select()
    })
  },
  { immediate: true }
)

function failRename(msg: string, viaBlur: boolean) {
  if (viaBlur) {
    cancelRenameDir()
    renameError.value = ''
    toast(msg)
    return
  }
  renameError.value = msg
  nextTick(() => renameInput.value?.focus())
}

/** 提交 / 取消重命名：Esc 取消；Enter / 失焦提交（校验空名、含 /、同级重名） */
function finishRename(ok: boolean, viaBlur = false) {
  const p = state.renamingDir
  if (!p || !ownsDir(p)) return
  if (!ok) {
    cancelRenameDir()
    renameError.value = ''
    return
  }
  const node = props.nodes.find((n) => n.path === p)
  const v = renameName.value.trim()
  if (!v) {
    failRename('名称不能为空', viaBlur)
    return
  }
  if (v.includes('/')) {
    failRename('不能包含 /', viaBlur)
    return
  }
  if (node && v === node.name) {
    cancelRenameDir()
    renameError.value = ''
    return
  }
  if (props.nodes.some((n) => n.path !== p && n.name === v)) {
    failRename('目标已存在', viaBlur)
    return
  }
  cancelRenameDir()
  renameError.value = ''
  void renameDir(p, v)
}

function onRenameEnter(e: KeyboardEvent) {
  if (e.isComposing) return
  finishRename(true)
}

function onRenameBlur() {
  // 只有输入框还挂在 DOM 上才提交（Enter / Esc 已经先关闭了输入行）
  if (state.renamingDir) finishRename(true, true)
}

function parentOf(p: string): string {
  const i = p.lastIndexOf('/')
  return i < 0 ? '' : p.slice(0, i)
}

/* ---------------- 拖拽源 ---------------- */

function onNoteDragStart(e: DragEvent, n: NoteMeta, dir: string, i: number) {
  if (!reorderable.value) {
    e.preventDefault()
    return
  }
  drag.kind = 'note'
  drag.id = n.id
  drag.from = dir
  drag.index = i
  drag.active = true
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', n.id)
  }
}

function onDirDragStart(e: DragEvent, node: TreeNode, i: number) {
  if (!reorderable.value || isRootPath(node.path)) {
    e.preventDefault()
    return
  }
  drag.kind = 'dir'
  drag.id = node.path
  drag.from = parentOf(node.path)
  drag.index = i
  drag.active = true
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', node.path)
  }
}

function onDragEnd() {
  resetDrag()
}

/* ---------------- 拖拽经过 ---------------- */

function onNoteDragOver(e: DragEvent, n: NoteMeta, dir: string, i: number) {
  if (!drag.kind || !reorderable.value) return
  e.preventDefault()
  e.stopPropagation()
  const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
  const pos = e.clientY < r.top + r.height / 2 ? 'before' : 'after'
  drag.overKey = 'n:' + n.id
  drag.overPos = pos
  drag.target = { dir, index: pos === 'before' ? i : i + 1 }
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
}

function onDirDragOver(e: DragEvent, node: TreeNode, i: number) {
  if (!drag.kind || !reorderable.value) return
  // 目录不能拖到自己或自己的子孙上
  if (drag.kind === 'dir' && (node.path === drag.id || node.path.startsWith(drag.id + '/'))) return
  e.preventDefault()
  e.stopPropagation()
  const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
  const rel = (e.clientY - r.top) / r.height
  const root = isRootPath(node.path)
  if (drag.kind === 'note' || root || (rel >= 0.3 && rel <= 0.7)) {
    // 放进该目录顶部
    drag.overKey = 'd:' + node.path
    drag.overPos = 'into'
    drag.target = { dir: node.path, index: 0 }
  } else {
    // 目录在同一父级里前后插入（重排或跨父移动）
    const parent = parentOf(node.path)
    if (!parent) return
    const pos = rel < 0.3 ? 'before' : 'after'
    drag.overKey = 'd:' + node.path
    drag.overPos = pos
    drag.target = { dir: parent, index: pos === 'before' ? i : i + 1 }
  }
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
}

function onEmptyDragOver(e: DragEvent, node: TreeNode) {
  if (!drag.kind || !reorderable.value) return
  if (drag.kind === 'dir' && (node.path === drag.id || node.path.startsWith(drag.id + '/'))) return
  e.preventDefault()
  e.stopPropagation()
  drag.overKey = 'e:' + node.path
  drag.overPos = 'into'
  drag.target = { dir: node.path, index: 0 }
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
}

/* ---------------- 放下 ---------------- */

function onDrop(e: DragEvent) {
  if (!drag.kind || !drag.target) return
  e.preventDefault()
  e.stopPropagation()
  const kind = drag.kind
  const id = drag.id
  const from = drag.from
  const orig = drag.index
  const t = { ...drag.target }
  // 同容器内插入：目标下标是「移除自身前」算的，需要按移除后调整
  let idx = t.index
  if (t.dir === from && orig >= 0 && orig < idx) idx--
  resetDrag()
  if (t.dir === from && idx === orig) return
  if (kind === 'note') void moveNoteTo(id, t.dir, idx)
  else void moveDirTo(id, t.dir, idx)
}
</script>

<template>
  <template v-for="(node, di) in props.nodes" :key="node.path">
    <!-- 就地重命名目录：输入行替换原目录行，Enter / 失焦提交，Esc 取消 -->
    <div v-if="state.renamingDir === node.path" class="newdir-row rename-row" :style="'--d:' + props.depth">
      <svg class="ficon"><use href="#i-folder"></use></svg>
      <input
        :ref="setRenameInput"
        class="newdir-input"
        :data-rename="node.path"
        v-model="renameName"
        type="text"
        placeholder="目录名"
        :aria-label="'重命名目录 ' + node.name"
        autocomplete="off"
        @keydown.enter.prevent="onRenameEnter"
        @keydown.esc.prevent="finishRename(false)"
        @blur="onRenameBlur"
      />
      <span v-if="renameError" class="rename-err">{{ renameError }}</span>
    </div>
    <div
      v-else
      class="tree-row tree-dir"
      :class="{
        'is-open': isOpen(node),
        'is-dragging': drag.active && drag.kind === 'dir' && drag.id === node.path,
        'drop-before': drag.overKey === 'd:' + node.path && drag.overPos === 'before',
        'drop-after': drag.overKey === 'd:' + node.path && drag.overPos === 'after',
        'drop-into': drag.overKey === 'd:' + node.path && drag.overPos === 'into',
      }"
      :data-dir="node.path"
      :draggable="reorderable && !isRootPath(node.path) ? 'true' : undefined"
      :style="'--d:' + props.depth"
      :aria-selected="dirSelected(node.path) ? 'true' : 'false'"
      @click="selectDir(node.path)"
      @contextmenu.prevent.stop="openDirCtx($event, node, isRootPath(node.path))"
      @dragstart="onDirDragStart($event, node, di)"
      @dragover="onDirDragOver($event, node, di)"
      @drop="onDrop"
      @dragend="onDragEnd"
    >
      <button
        class="caret"
        :aria-expanded="isOpen(node) ? 'true' : 'false'"
        :aria-label="isOpen(node) ? '折叠' : '展开'"
        @click.stop="toggleDir(node.path)"
      >
        <svg><use href="#i-chev"></use></svg>
      </button>
      <svg class="ficon"><use :href="'#i-' + (isOpen(node) ? 'folder-open' : 'folder')"></use></svg>
      <span class="tname">{{ node.name }}</span>
      <span class="count">{{ node.total }}</span>
      <button
        class="row-add"
        title="新建子目录"
        :aria-label="'在 ' + node.path + ' 下新建子目录'"
        @click.stop="startSubdir(node.path)"
      >
        <svg class="i" style="width:13px;height:13px"><use href="#i-plus"></use></svg>
      </button>
    </div>

    <template v-if="isOpen(node)">
      <!-- 就地新建子目录：输入行缩进到子级，位于该目录内容的第一行 -->
      <div v-if="state.newDirParent === node.path" class="newdir-row" :style="'--d:' + (props.depth + 1)">
        <svg class="ficon"><use href="#i-folder"></use></svg>
        <input
          :ref="setNewDirInput"
          class="newdir-input"
          :data-parent="node.path"
          v-model="newDirName"
          type="text"
          placeholder="子目录名，可用 / 分层"
          :aria-label="'在 ' + node.path + ' 下新建子目录'"
          autocomplete="off"
          @keydown.enter.prevent="finishNewDir(true)"
          @keydown.esc.prevent="finishNewDir(false)"
          @blur="finishNewDir(true)"
        />
      </div>

      <button
        v-for="(n, ni) in node.notes"
        :key="n.id"
        class="tree-row tree-note"
        :class="{
          'is-dragging': drag.active && drag.kind === 'note' && drag.id === n.id,
          'drop-before': drag.overKey === 'n:' + n.id && drag.overPos === 'before',
          'drop-after': drag.overKey === 'n:' + n.id && drag.overPos === 'after',
        }"
        :data-id="n.id"
        :draggable="reorderable ? 'true' : undefined"
        :style="'--d:' + (props.depth + 1)"
        :aria-current="state.selected === n.id ? 'true' : undefined"
        @click="openRow(n.id)"
        @contextmenu.prevent.stop="openNoteCtx($event, n, node.path)"
        @dragstart="onNoteDragStart($event, n, node.path, ni)"
        @dragover="onNoteDragOver($event, n, node.path, ni)"
        @drop="onDrop"
        @dragend="onDragEnd"
      >
        <svg class="nicon"><use href="#i-file"></use></svg>
        <span class="tname" :class="{ empty: !n.title || n.title === '无标题' }">{{ n.title || '无标题' }}</span>
        <span class="ttime">{{ when(n.updated) }}</span>
      </button>

      <NoteTree v-if="node.dirs.length" :nodes="node.dirs" :depth="props.depth + 1" />

      <!-- 空目录：不显示占位文字，只保留一条不可见的放置区，仍可把笔记/目录拖进来 -->
      <div
        v-if="!node.notes.length && !node.dirs.length"
        class="tree-empty-slot"
        :class="{ 'drop-into': drag.overKey === 'e:' + node.path }"
        :style="'--d:' + (props.depth + 1)"
        :data-empty-dir="node.path"
        @dragover="onEmptyDragOver($event, node)"
        @drop="onDrop"
      ></div>
    </template>
  </template>
</template>
