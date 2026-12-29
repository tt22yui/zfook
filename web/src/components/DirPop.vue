<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { allDirPaths, moveCurrentTo, openDirInput, ROOT_DIR, ROOT_LABEL, state } from '../state'
import { baseOf } from '../lib/utils'

const popRef = ref<HTMLElement | null>(null)
const pos = reactive({ left: 0, top: 0 })

/** 目标目录候选：首项固定是根目录（root），其余按目录树顺序平铺 */
const dirs = computed(() => [ROOT_DIR, ...allDirPaths(state.roots)])
const currentDir = computed(() => {
  const n = state.note
  if (!n) return ''
  return n.dir || state.prefs.dir || ROOT_DIR
})

/** 缩进层级：root → 0，root/x → 0，root/x/y → 1 */
function depthOf(d: string): number {
  return Math.max(0, d.split('/').length - 2)
}

/** 展示名：root → 「根目录」，其余取最后一段 */
function labelOf(d: string): string {
  return d === ROOT_DIR ? ROOT_LABEL : baseOf(d)
}

watch(
  () => state.dirPopOpen,
  async (open) => {
    if (!open) return
    await nextTick()
    const pick = document.getElementById('dirPick')
    const pop = popRef.value
    if (!pick || !pop) return
    const rect = pick.getBoundingClientRect()
    pos.left = Math.max(12, Math.min(rect.left, window.innerWidth - 260))
    pos.top = rect.bottom + 6
  }
)

function choose(d: string) {
  state.dirPopOpen = false
  if (d === '__new') {
    openDirInput()
    return
  }
  void moveCurrentTo(d)
}
</script>

<template>
  <div v-if="state.dirPopOpen" ref="popRef" class="pop" id="dirPop" :style="{ left: pos.left + 'px', top: pos.top + 'px' }">
    <div class="pop-head">移动到</div>
    <div id="dirPopList">
      <button
        v-for="d in dirs"
        :key="d"
        class="pop-item"
        :data-dir="d"
        :style="'--d:' + depthOf(d)"
        :aria-current="d === currentDir ? 'true' : undefined"
        @click="choose(d)"
      >
        <svg><use href="#i-folder"></use></svg>
        <span class="pname" :title="labelOf(d)">{{ labelOf(d) }}</span>
        <span v-if="d === currentDir" class="pop-cur">当前</span>
      </button>
      <div class="pop-sep"></div>
      <button class="pop-item pop-new" data-dir="__new" @click="choose('__new')">
        <svg><use href="#i-plus"></use></svg><span class="pname">新建目录…</span>
      </button>
    </div>
  </div>
</template>
