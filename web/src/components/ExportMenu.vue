<script setup lang="ts">
/**
 * 顶栏「导出」按钮（方案 A：标准下拉菜单）。
 * 按钮在 #noteActions 里（只有打开笔记时才显示），菜单用 Teleport 挂到 body：
 * 靠按钮右边缘对齐 + 视口内夹取，390px 窄屏也不会溢出。
 * 关闭时机：点菜单项、点外部、Esc、窗口 resize、切笔记 / 切视图 / 笔记被关掉。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { exportNoteMarkdown, exportNotePdf, exportTitle, state } from '../state'

const btnRef = ref<HTMLButtonElement | null>(null)
const menuRef = ref<HTMLElement | null>(null)
const open = ref(false)
const pos = reactive({ left: 0, top: 0 })
/** 菜单头部展示的当前笔记标题（打开菜单时按编辑器最新内容取，与导出文件名保持一致） */
const menuTitle = ref('无标题')

/** 只有编辑视图且打开了笔记才有导出入口（与 #noteActions 的显隐规则一致） */
const hasNote = computed(() => state.view === 'editor' && !!state.note)

/** 把菜单放到按钮下方、靠右对齐，并夹取在视口内 */
function placeMenu() {
  const btn = btnRef.value
  const menu = menuRef.value
  if (!btn || !menu) return
  const rect = btn.getBoundingClientRect()
  const w = menu.offsetWidth || 244
  const h = menu.offsetHeight || 0
  const left = Math.max(8, Math.min(rect.right - w, window.innerWidth - w - 8))
  const top = Math.max(8, Math.min(rect.bottom + 6, window.innerHeight - h - 8))
  pos.left = Math.round(left)
  pos.top = Math.round(top)
}

async function toggleMenu() {
  if (open.value) {
    closeMenu()
    return
  }
  if (!hasNote.value) return
  menuTitle.value = exportTitle() || '无标题'
  open.value = true
  await nextTick()
  placeMenu()
}

function closeMenu() {
  open.value = false
}

/** 选项点击：先收起菜单（立即给反馈），再执行导出 */
function pick(kind: 'md' | 'pdf') {
  closeMenu()
  if (kind === 'md') {
    void exportNoteMarkdown()
    return
  }
  void exportNotePdf()
}

function onDocMousedown(e: MouseEvent) {
  if (!open.value) return
  const t = e.target as Node | null
  if (btnRef.value?.contains(t) || menuRef.value?.contains(t)) return
  closeMenu()
}

function onKeydown(e: KeyboardEvent) {
  if (open.value && e.key === 'Escape') closeMenu()
}

function onResize() {
  if (open.value) closeMenu()
}

// 切笔记 / 进回收站 / 笔记被关掉（hasNote 变 false）都收起菜单
watch(hasNote, (v) => {
  if (!v) closeMenu()
})
watch(
  () => state.note?.id ?? '',
  () => closeMenu()
)

onMounted(() => {
  document.addEventListener('mousedown', onDocMousedown)
  document.addEventListener('keydown', onKeydown)
  window.addEventListener('resize', onResize)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocMousedown)
  document.removeEventListener('keydown', onKeydown)
  window.removeEventListener('resize', onResize)
})
</script>

<template>
  <button
    ref="btnRef"
    type="button"
    class="icon-btn export-btn"
    :class="{ 'is-open': open }"
    id="exportBtn"
    :disabled="!hasNote"
    :title="hasNote ? '导出 Markdown / PDF' : '导出（先打开一篇笔记）'"
    aria-label="导出"
    aria-haspopup="menu"
    :aria-expanded="open ? 'true' : 'false'"
    @mousedown.prevent
    @click="toggleMenu"
  >
    <svg class="i"><use href="#i-download"></use></svg>
  </button>

  <Teleport to="body">
    <div
      v-if="open"
      ref="menuRef"
      class="exp-pop"
      id="exportMenu"
      role="menu"
      aria-label="导出"
      :style="{ left: pos.left + 'px', top: pos.top + 'px' }"
    >
      <div class="exp-head">
        <b>{{ menuTitle }}</b>
        <span>导出当前笔记</span>
      </div>

      <button class="exp-item" type="button" role="menuitem" data-export="md" @click="pick('md')">
        <span class="badge md" aria-hidden="true">.md</span>
        <span class="exp-txt">
          <b>Markdown 文件</b>
          <span>Markdown 文本 · 图片内嵌</span>
        </span>
        <svg class="i arrow" aria-hidden="true"><use href="#i-chev"></use></svg>
      </button>

      <button class="exp-item" type="button" role="menuitem" data-export="pdf" @click="pick('pdf')">
        <span class="badge pdf" aria-hidden="true">.pdf</span>
        <span class="exp-txt">
          <b>PDF 文档</b>
          <span>后台生成 PDF · 含图片</span>
        </span>
        <svg class="i arrow" aria-hidden="true"><use href="#i-chev"></use></svg>
      </button>

      <div class="exp-foot">
        <svg class="i" aria-hidden="true"><use href="#i-info"></use></svg>
        文件名用笔记标题，图片一并导出
      </div>
    </div>
  </Teleport>
</template>
