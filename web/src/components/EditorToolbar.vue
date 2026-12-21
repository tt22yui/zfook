<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { TABLE_MAX, type MdAction, type TableSize } from './editor/commands'

const props = defineProps<{ hidden?: boolean }>()
const emit = defineEmits<{ (e: 'action', kind: MdAction, arg?: TableSize): void }>()

const headBtnRef = ref<HTMLButtonElement | null>(null)
const headMenuRef = ref<HTMLElement | null>(null)
const headOpen = ref(false)
const headPos = reactive({ left: 0, top: 0 })

const listBtnRef = ref<HTMLButtonElement | null>(null)
const listMenuRef = ref<HTMLElement | null>(null)
const listOpen = ref(false)
const listPos = reactive({ left: 0, top: 0 })

const LIST_OPTIONS = [
  { kind: 'ul' as MdAction, label: '无序列表', tag: '•' },
  { kind: 'ol' as MdAction, label: '有序列表', tag: '1.' },
  { kind: 'task' as MdAction, label: '任务列表', tag: '☑' },
]

const tableBtnRef = ref<HTMLButtonElement | null>(null)
const tableMenuRef = ref<HTMLElement | null>(null)
const tableOpen = ref(false)
const tablePos = reactive({ left: 0, top: 0 })
const tRows = ref(1)
const tCols = ref(1)
let tDragging = false

const HEAD_OPTIONS = [
  { level: 1, label: '一级标题', key: 'h1' as MdAction },
  { level: 2, label: '二级标题', key: 'h2' as MdAction },
  { level: 3, label: '三级标题', key: 'h3' as MdAction },
  { level: 4, label: '四级标题', key: 'h4' as MdAction },
  { level: 5, label: '五级标题', key: 'h5' as MdAction },
]

// 表格常用尺寸（方案 B）：最多 8×8
const TABLE_PRESETS: TableSize[] = [
  { rows: 2, cols: 2 },
  { rows: 3, cols: 3 },
  { rows: 4, cols: 4 },
  { rows: 6, cols: 4 },
]

function fire(kind: MdAction, arg?: TableSize) {
  emit('action', kind, arg)
}

/** 把菜单放到触发按钮下方，并夹取在视口内 */
function placeMenu(btn: HTMLElement | null, menu: HTMLElement | null, pos: { left: number; top: number }) {
  if (!btn || !menu) return
  const rect = btn.getBoundingClientRect()
  const w = menu.offsetWidth
  const h = menu.offsetHeight
  pos.left = Math.max(8, Math.min(rect.left, window.innerWidth - w - 8))
  pos.top = Math.max(8, Math.min(rect.bottom + 6, window.innerHeight - h - 8))
}

/* ---------------- 标题级别菜单 ---------------- */

async function toggleHeadMenu() {
  if (headOpen.value) {
    headOpen.value = false
    return
  }
  tableOpen.value = false
  listOpen.value = false
  headOpen.value = true
  await nextTick()
  placeMenu(headBtnRef.value, headMenuRef.value, headPos)
}

function pickHead(kind: MdAction) {
  headOpen.value = false
  emit('action', kind)
}

/* ---------------- 列表二级菜单（无序 / 有序 / 任务） ---------------- */

async function toggleListMenu() {
  if (listOpen.value) {
    listOpen.value = false
    return
  }
  headOpen.value = false
  closeTableMenu()
  listOpen.value = true
  await nextTick()
  placeMenu(listBtnRef.value, listMenuRef.value, listPos)
}

function pickList(kind: MdAction) {
  listOpen.value = false
  emit('action', kind)
}

/* ---------------- 表格尺寸菜单（8×8 网格 + 常用尺寸） ---------------- */

function setTableHover(cell: HTMLElement | null) {
  if (!cell) return
  const r = Number(cell.dataset.r || 1)
  const c = Number(cell.dataset.c || 1)
  tRows.value = Math.min(TABLE_MAX, Math.max(1, r))
  tCols.value = Math.min(TABLE_MAX, Math.max(1, c))
}

async function toggleTableMenu() {
  if (tableOpen.value) {
    tableOpen.value = false
    tDragging = false
    return
  }
  headOpen.value = false
  listOpen.value = false
  tRows.value = 1
  tCols.value = 1
  tableOpen.value = true
  await nextTick()
  placeMenu(tableBtnRef.value, tableMenuRef.value, tablePos)
}

function closeTableMenu() {
  tableOpen.value = false
  tDragging = false
}

function pickTableSize(r: number, c: number) {
  closeTableMenu()
  emit('action', 'table', { rows: r, cols: c })
}

function cellFromPoint(x: number, y: number): HTMLElement | null {
  const el = document.elementFromPoint(x, y) as HTMLElement | null
  const cell = el?.closest('.tcell') as HTMLElement | null
  if (!cell || !tableMenuRef.value?.contains(cell)) return null
  return cell
}

function onGridPointerDown(e: PointerEvent) {
  e.preventDefault()
  const grid = e.currentTarget as HTMLElement
  tDragging = true
  try {
    grid.setPointerCapture(e.pointerId)
  } catch {
    /* ignore */
  }
  setTableHover(cellFromPoint(e.clientX, e.clientY) || (e.target as HTMLElement).closest('.tcell'))
}

function onGridPointerMove(e: PointerEvent) {
  if (!tableOpen.value) return
  const cell = cellFromPoint(e.clientX, e.clientY)
  if (cell) setTableHover(cell)
}

function onDocPointerUp() {
  if (!tableOpen.value || !tDragging) return
  tDragging = false
  pickTableSize(tRows.value, tCols.value)
}

/* ---------------- 全局关闭逻辑 ---------------- */

function closeAll() {
  headOpen.value = false
  listOpen.value = false
  closeTableMenu()
}

function onDocMousedown(e: MouseEvent) {
  const t = e.target as Node | null
  if (headOpen.value && !headBtnRef.value?.contains(t) && !headMenuRef.value?.contains(t)) headOpen.value = false
  if (listOpen.value && !listBtnRef.value?.contains(t) && !listMenuRef.value?.contains(t)) listOpen.value = false
  if (tableOpen.value && !tableBtnRef.value?.contains(t) && !tableMenuRef.value?.contains(t)) closeTableMenu()
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') closeAll()
}

function onResize() {
  closeAll()
}

watch(
  () => props.hidden,
  (v) => {
    if (v) closeAll()
  }
)

onMounted(() => {
  document.addEventListener('mousedown', onDocMousedown)
  document.addEventListener('pointerup', onDocPointerUp)
  document.addEventListener('keydown', onKeydown)
  window.addEventListener('resize', onResize)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocMousedown)
  document.removeEventListener('pointerup', onDocPointerUp)
  document.removeEventListener('keydown', onKeydown)
  window.removeEventListener('resize', onResize)
})
</script>

<template>
  <div class="md-tools" id="mdTools" :hidden="props.hidden" aria-label="Markdown 工具">
    <button class="tb" data-md="bold" title="加粗（Ctrl+B）" aria-label="加粗" @mousedown.prevent @click="fire('bold')">
      <b>B</b>
    </button>
    <button class="tb" data-md="italic" title="斜体（Ctrl+I）" aria-label="斜体" @mousedown.prevent @click="fire('italic')">
      <i>I</i>
    </button>
    <button
      ref="headBtnRef"
      class="tb"
      data-md="head"
      title="标题（1~5 级）"
      aria-label="标题级别"
      aria-haspopup="menu"
      :aria-expanded="headOpen ? 'true' : 'false'"
      :aria-pressed="headOpen ? 'true' : 'false'"
      @mousedown.prevent
      @click="toggleHeadMenu"
    >
      <span class="tb-h">H</span>
    </button>
    <span class="tb-sep"></span>
    <button class="tb" data-md="quote" title="引用" aria-label="引用" @mousedown.prevent @click="fire('quote')">
      <svg class="i"><use href="#i-quote"></use></svg>
    </button>
    <button
      ref="listBtnRef"
      class="tb"
      data-md="list"
      title="列表（无序 / 有序 / 任务）"
      aria-label="列表"
      aria-haspopup="menu"
      :aria-expanded="listOpen ? 'true' : 'false'"
      :aria-pressed="listOpen ? 'true' : 'false'"
      @mousedown.prevent
      @click="toggleListMenu"
    >
      <svg class="i"><use href="#i-ul"></use></svg>
    </button>
    <button
      class="tb"
      data-md="code"
      title="代码（有选中且跨行则用代码块）"
      aria-label="代码"
      @mousedown.prevent
      @click="fire('code')"
    >
      <span class="tb-mono">&lt;/&gt;</span>
    </button>
    <span class="tb-sep"></span>
    <button class="tb" data-md="link" title="链接" aria-label="链接" @mousedown.prevent @click="fire('link')">
      <svg class="i"><use href="#i-link"></use></svg>
    </button>
    <button class="tb" data-md="image" title="图片" aria-label="图片" @mousedown.prevent @click="fire('image')">
      <svg class="i"><use href="#i-image"></use></svg>
    </button>
    <button
      ref="tableBtnRef"
      class="tb"
      data-md="table"
      title="表格（最多 8×8）"
      aria-label="插入表格"
      aria-haspopup="grid"
      :aria-expanded="tableOpen ? 'true' : 'false'"
      :aria-pressed="tableOpen ? 'true' : 'false'"
      @mousedown.prevent
      @click="toggleTableMenu"
    >
      <svg class="i"><use href="#i-table"></use></svg>
    </button>

    <Teleport to="body">
      <div
        v-if="headOpen"
        ref="headMenuRef"
        class="md-menu"
        id="headMenu"
        role="menu"
        aria-label="标题级别"
        :style="{ left: headPos.left + 'px', top: headPos.top + 'px' }"
      >
        <div class="md-menu-head">标题级别</div>
        <button
          v-for="opt in HEAD_OPTIONS"
          :key="opt.level"
          class="md-menu-item"
          :class="'lv' + opt.level"
          role="menuitem"
          :data-level="opt.level"
          @mousedown.prevent
          @click="pickHead(opt.key)"
        >
          <span class="md-menu-tag">H{{ opt.level }}</span>
          <span class="md-menu-text">{{ opt.label }}</span>
        </button>
        <div class="pop-sep"></div>
        <button class="md-menu-item md-menu-plain" role="menuitem" data-level="0" @mousedown.prevent @click="pickHead('paragraph')">
          <span class="md-menu-tag">¶</span>
          <span class="md-menu-text">正文</span>
        </button>
      </div>

      <div
        v-if="listOpen"
        ref="listMenuRef"
        class="md-menu"
        id="listMenu"
        role="menu"
        aria-label="列表类型"
        :style="{ left: listPos.left + 'px', top: listPos.top + 'px' }"
      >
        <div class="md-menu-head">列表</div>
        <button
          v-for="opt in LIST_OPTIONS"
          :key="opt.kind"
          class="md-menu-item"
          role="menuitem"
          :data-kind="opt.kind"
          @mousedown.prevent
          @click="pickList(opt.kind)"
        >
          <span class="md-menu-tag">
            <svg v-if="opt.kind === 'task'" class="i" style="width: 15px; height: 15px"><use href="#i-task"></use></svg>
            <template v-else>{{ opt.tag }}</template>
          </span>
          <span class="md-menu-text">{{ opt.label }}</span>
        </button>
      </div>

      <div
        v-if="tableOpen"
        ref="tableMenuRef"
        class="md-menu table-menu"
        id="tableMenu"
        role="dialog"
        aria-label="选择表格尺寸"
        :style="{ left: tablePos.left + 'px', top: tablePos.top + 'px' }"
      >
        <div class="tbig-row">
          <span class="tbig-dim">{{ tRows }} × {{ tCols }}</span>
          <span class="tbig-sub">行 × 列</span>
        </div>
        <div
          class="tgrid"
          role="grid"
          :aria-label="`${TABLE_MAX} × ${TABLE_MAX} 表格网格`"
          @pointerdown="onGridPointerDown"
          @pointermove="onGridPointerMove"
        >
          <template v-for="r in TABLE_MAX" :key="r">
            <div
              v-for="c in TABLE_MAX"
              :key="r + '-' + c"
              class="tcell"
              :class="{ on: r <= tRows && c <= tCols, hot: r === tRows && c === tCols }"
              :data-r="r"
              :data-c="c"
              role="gridcell"
              :aria-label="r + ' 行 ' + c + ' 列'"
            ></div>
          </template>
        </div>
        <div class="tpresets">
          <span>常用</span>
          <button
            v-for="p in TABLE_PRESETS"
            :key="p.rows + 'x' + p.cols"
            class="tchip"
            :data-preset="p.rows + ',' + p.cols"
            :aria-label="`插入 ${p.rows} 行 ${p.cols} 列表格`"
            @mousedown.prevent
            @click="pickTableSize(p.rows, p.cols)"
          >
            {{ p.rows }}×{{ p.cols }}
          </button>
        </div>
        <div class="tfoot">将插入 <b>{{ tRows }} 行 × {{ tCols }} 列</b> 表格</div>
      </div>
    </Teleport>
  </div>
</template>
