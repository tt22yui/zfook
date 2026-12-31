<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import type { ComponentPublicInstance } from 'vue'
import {
  cancelNewDir,
  cancelRenameDir,
  createDir,
  expandPath,
  moveDirTo,
  moveNoteTo,
  openDirCtx,
  openNote,
  openNoteCtx,
  persistPrefs,
  renameDir,
  ROOT_DIR,
  selectDir,
  startNewDir,
  state,
  toast,
  toggleDir,
} from '../state'
import type { NoteMeta, TreeNode } from '../types'
import { when } from '../lib/utils'
import {
  clearPointerDown,
  drag,
  isRowClickSuppressed,
  notePointerDown,
  pointerMovedBeyondThreshold,
  resetDrag,
  suppressRowClick,
} from '../lib/drag'

const props = withDefaults(
  defineProps<{ nodes: TreeNode[]; depth?: number; rootNotes?: NoteMeta[] }>(),
  { depth: 0, rootNotes: () => [] }
)

const reorderable = computed(() => !state.railSearch.trim())

function isOpen(node: TreeNode): boolean {
  return !state.prefs.collapsed[node.path]
}

function dirSelected(path: string): boolean {
  return state.prefs.dir === path && !state.selected && state.view !== 'trash'
}

/** 正在播放删除过渡的节点（删除请求发出前给行加收起动画） */
function isLeaving(key: string): boolean {
  return !!state.leavingKeys[key]
}

/** 刚拖拽落位 / 改名刷新的行：短暂高亮 + 弹入 */
function isJustMoved(key: string): boolean {
  return state.movedKey === key
}

function openRow(id: string) {
  // 拖拽刚结束（dragend 后 300ms 内）忽略行 click，避免拖完笔记被打开
  if (isRowClickSuppressed()) return
  state.railOpen = false
  openNote(id).catch((e: any) => toast('打开失败：' + (e?.message || e)))
}

/**
 * 目录行 click：选中该目录 + 展开 / 收起（toggleDir）。
 * 之前只有 caret 能开合，点目录行没反应 —— 这里两件事一起做，展开状态照旧持久化到 prefs.collapsed。
 * 拖拽刚结束 300ms 内补发的 click 直接忽略（避免拖完目录被误开合 / 误选中）。
 */
function onDirClick(path: string) {
  if (isRowClickSuppressed()) return
  selectDir(path)
  toggleDir(path)
}

/** caret click：只展开 / 收起，不改变选中；拖拽后的补发 click 同样忽略 */
function onCaretClick(path: string) {
  if (isRowClickSuppressed()) return
  toggleDir(path)
}

/** 记录行 mousedown 起点：dragstart 时用位移阈值区分「误触」与「真拖动」 */
function onRowPointerDown(e: MouseEvent) {
  if (e.button !== 0) return
  notePointerDown(e.clientX, e.clientY)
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

/** dragstart 的统一阈值检查：位移不足阈值（mousedown 后手抖误触）时取消本次拖动 */
function allowDragStart(e: DragEvent): boolean {
  // 正在播放删除过渡的行不参与拖动
  const row = (e.currentTarget as HTMLElement | null)?.closest?.('.tree-row.is-leaving')
  if (row) {
    e.preventDefault()
    clearPointerDown()
    resetDrag()
    return false
  }
  if (!pointerMovedBeyondThreshold(e)) {
    e.preventDefault()
    clearPointerDown()
    resetDrag()
    return false
  }
  clearPointerDown()
  return true
}

function onNoteDragStart(e: DragEvent, n: NoteMeta, dir: string, i: number) {
  if (!reorderable.value) {
    e.preventDefault()
    return
  }
  if (!allowDragStart(e)) return
  drag.kind = 'note'
  drag.id = n.id
  drag.from = dir
  drag.index = i
  drag.active = true
  drag.moved = true
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', n.id)
  }
}

function onDirDragStart(e: DragEvent, node: TreeNode, i: number) {
  if (!reorderable.value) {
    e.preventDefault()
    return
  }
  if (!allowDragStart(e)) return
  drag.kind = 'dir'
  drag.id = node.path
  drag.from = parentOf(node.path)
  drag.index = i
  drag.active = true
  drag.moved = true
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', node.path)
  }
}

function onDragEnd() {
  // 拖拽结束：300ms 内忽略行 click / caret click（浏览器可能补发 click 导致误展开 / 误选中）
  suppressRowClick()
  clearPointerDown()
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
  if (drag.kind === 'note' || (rel >= 0.3 && rel <= 0.7)) {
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

/**
 * 顶层尾部放置区（depth 0）：拖到这里 = 落到根级（root）。
 * - 笔记：插到根级笔记末尾（index = rootNotes.length）
 * - 目录：成为顶层目录的最后一个（index = 顶层目录数）
 */
function onRootTailDragOver(e: DragEvent) {
  if (!drag.kind || !reorderable.value) return
  e.preventDefault()
  e.stopPropagation()
  drag.overKey = 'e:' + ROOT_DIR
  drag.overPos = 'into'
  drag.target = {
    dir: ROOT_DIR,
    index: drag.kind === 'note' ? props.rootNotes?.length ?? 0 : props.nodes.length,
  }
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
  suppressRowClick()
  clearPointerDown()
  resetDrag()
  if (t.dir === from && idx === orig) return
  // 放到目标目录（into）或笔记移入目标目录后，若目标目录折叠则展开，保证刚放入的内容立即可见；
  // 展开状态持久化，刷新后不会又折回去
  if (t.dir) {
    expandPath(t.dir)
    persistPrefs()
  }
  if (kind === 'note') void moveNoteTo(id, t.dir, idx)
  else void moveDirTo(id, t.dir, idx)
}
</script>

<template>
  <!-- 根级笔记（只有 depth 0 渲染）：root 这一行不渲染，根级笔记直接平铺在最外层 -->
  <template v-if="props.depth === 0">
    <button
      v-for="(n, ni) in props.rootNotes"
      :key="'root-' + n.id"
      class="tree-row tree-note"
      :class="{
        'is-leaving': isLeaving('n:' + n.id),
        'just-moved': isJustMoved('n:' + n.id),
        'is-dragging': drag.active && drag.kind === 'note' && drag.id === n.id,
        'drop-before': drag.overKey === 'n:' + n.id && drag.overPos === 'before',
        'drop-after': drag.overKey === 'n:' + n.id && drag.overPos === 'after',
      }"
      :data-id="n.id"
      :draggable="reorderable ? 'true' : undefined"
      style="--d: 0"
      :aria-current="state.selected === n.id ? 'true' : undefined"
      @mousedown="onRowPointerDown"
      @click="openRow(n.id)"
      @contextmenu.prevent.stop="openNoteCtx($event, n, ROOT_DIR)"
      @dragstart="onNoteDragStart($event, n, ROOT_DIR, ni)"
      @dragover="onNoteDragOver($event, n, ROOT_DIR, ni)"
      @drop="onDrop"
      @dragend="onDragEnd"
    >
      <svg class="nicon"><use href="#i-file"></use></svg>
      <span class="tname" :class="{ empty: !n.title || n.title === '无标题' }">{{ n.title || '无标题' }}</span>
      <span class="ttime">{{ when(n.updated) }}</span>
    </button>
  </template>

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
        'is-leaving': isLeaving('d:' + node.path),
        'just-moved': isJustMoved('d:' + node.path),
        'is-dragging': drag.active && drag.kind === 'dir' && drag.id === node.path,
        'drop-before': drag.overKey === 'd:' + node.path && drag.overPos === 'before',
        'drop-after': drag.overKey === 'd:' + node.path && drag.overPos === 'after',
        'drop-into': drag.overKey === 'd:' + node.path && drag.overPos === 'into',
      }"
      :data-dir="node.path"
      :draggable="reorderable ? 'true' : undefined"
      :style="'--d:' + props.depth"
      :aria-selected="dirSelected(node.path) ? 'true' : 'false'"
      @mousedown="onRowPointerDown"
      @click="onDirClick(node.path)"
      @contextmenu.prevent.stop="openDirCtx($event, node, false)"
      @dragstart="onDirDragStart($event, node, di)"
      @dragover="onDirDragOver($event, node, di)"
      @drop="onDrop"
      @dragend="onDragEnd"
    >
      <button
        class="caret"
        :aria-expanded="isOpen(node) ? 'true' : 'false'"
        :aria-label="isOpen(node) ? '折叠' : '展开'"
        @mousedown="onRowPointerDown"
        @click.stop="onCaretClick(node.path)"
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
          'is-leaving': isLeaving('n:' + n.id),
          'just-moved': isJustMoved('n:' + n.id),
          'is-dragging': drag.active && drag.kind === 'note' && drag.id === n.id,
          'drop-before': drag.overKey === 'n:' + n.id && drag.overPos === 'before',
          'drop-after': drag.overKey === 'n:' + n.id && drag.overPos === 'after',
        }"
        :data-id="n.id"
        :draggable="reorderable ? 'true' : undefined"
        :style="'--d:' + (props.depth + 1)"
        :aria-current="state.selected === n.id ? 'true' : undefined"
        @mousedown="onRowPointerDown"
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

  <!-- 顶层尾部放置区（depth 0）：把笔记 / 目录拖到目录树末尾空白处 = 落到根级 -->
  <div
    v-if="props.depth === 0"
    class="tree-empty-slot root-tail"
    :class="{ 'drop-into': drag.overKey === 'e:' + ROOT_DIR }"
    data-empty-dir="root"
    @dragover="onRootTailDragOver"
    @drop="onDrop"
  ></div>
</template>
