<script setup lang="ts">
import { nextTick, reactive, ref, watch } from 'vue'
import { setAutosave, setTheme, showTrash, state, cleanupAttachments } from '../state'
import type { ThemePref } from '../types'

const popRef = ref<HTMLElement | null>(null)
const pos = reactive({ left: 0, top: 0 })

watch(
  () => state.settingsOpen,
  async (open) => {
    if (!open) return
    await nextTick()
    const btn = document.getElementById('setBtn')
    const pop = popRef.value
    if (!btn || !pop) return
    const rect = btn.getBoundingClientRect()
    const w = pop.offsetWidth
    const h = pop.offsetHeight
    pos.left = Math.max(12, Math.min(rect.left - w + rect.width, window.innerWidth - w - 12))
    pos.top = Math.max(12, Math.min(rect.bottom + 6, window.innerHeight - h - 12))
  }
)

function pickTheme(t: ThemePref) {
  if (state.prefs.theme !== t) setTheme(t)
}

function pickAuto(min: number) {
  if (state.prefs.autosaveMin !== min) setAutosave(min)
}

function goTrash() {
  state.settingsOpen = false
  void showTrash()
}

function goAbout() {
  state.settingsOpen = false
  state.aboutOpen = true
}

function runCleanup() {
  if (state.cleaningAttachments) return
  void cleanupAttachments()
}
</script>

<template>
  <div
    v-if="state.settingsOpen"
    ref="popRef"
    class="pop set-pop"
    id="setPop"
    :style="{ left: pos.left + 'px', top: pos.top + 'px' }"
  >
    <div class="pop-head">设置</div>
    <div class="set-row">
      <span class="set-k">外观</span>
      <div class="seg" role="group" aria-label="外观主题">
        <button
          class="seg-btn"
          data-theme-val="auto"
          title="跟随系统深浅色"
          :aria-pressed="state.prefs.theme === 'auto' ? 'true' : 'false'"
          @click="pickTheme('auto')"
        >
          自动
        </button>
        <button
          class="seg-btn"
          data-theme-val="dark"
          :aria-pressed="state.prefs.theme === 'dark' ? 'true' : 'false'"
          @click="pickTheme('dark')"
        >
          深色
        </button>
        <button
          class="seg-btn"
          data-theme-val="light"
          :aria-pressed="state.prefs.theme === 'light' ? 'true' : 'false'"
          @click="pickTheme('light')"
        >
          浅色
        </button>
      </div>
    </div>
    <div class="set-row">
      <span class="set-k">自动保存</span>
      <div class="seg seg-mini" role="group" aria-label="自动保存间隔">
        <button
          v-for="m in [1, 5, 10, 30]"
          :key="m"
          class="seg-btn"
          :data-auto="m"
          :title="m === 1 ? '每分钟' : `每 ${m} 分钟`"
          :aria-pressed="state.prefs.autosaveMin === m ? 'true' : 'false'"
          @click="pickAuto(m)"
        >
          {{ m }} 分
        </button>
      </div>
    </div>
    <button class="set-row set-btn" id="setTrash" @click="goTrash">
      <svg class="i" style="width: 15px; height: 15px"><use href="#i-trash"></use></svg>
      <span class="pname">回收站</span>
      <span class="set-count" id="setTrashCount">{{ state.trash.length }}</span>
    </button>
    <button
      class="set-row set-btn"
      id="setCleanup"
      title="删除未被任何笔记引用的图片附件（每天也会自动清理一次）"
      :disabled="state.cleaningAttachments"
      @click="runCleanup"
    >
      <svg class="i" style="width: 15px; height: 15px"><use href="#i-sweep"></use></svg>
      <span class="pname">{{ state.cleaningAttachments ? '正在清理未引用图片…' : '清理未引用图片' }}</span>
    </button>
    <div class="pop-sep"></div>
    <button class="set-row set-btn" id="setAbout" @click="goAbout">
      <svg class="i" style="width: 15px; height: 15px"><use href="#i-help"></use></svg>
      <span class="pname">关于与快捷键</span>
    </button>
  </div>
</template>
