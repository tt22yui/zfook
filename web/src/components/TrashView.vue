<script setup lang="ts">
import { computed } from 'vue'
import { destroyTrash, displayDir, restoreTrash, state } from '../state'
import { fullTime } from '../lib/utils'

const items = computed(() =>
  state.trash.slice().sort((a, b) => (b.deletedAt || '').localeCompare(a.deletedAt || ''))
)
const soon = computed(() => state.trash.reduce((m, t) => Math.min(m, t.daysLeft), 999))
const metaText = computed(() => {
  if (!state.trash.length) return ''
  return `${state.trash.length} 篇 · 最近一篇 ${soon.value} 天后清理`
})

function restore(id: string) {
  void restoreTrash(id)
}
</script>

<template>
  <div id="trashView">
    <div class="trash-inner">
      <div class="trash-head">
        <h1>回收站</h1>
        <p>删除的笔记会在这里停留 <b style="color: var(--fg)">30 天</b>，到期自动从磁盘移除。</p>
        <p id="trashMeta">{{ metaText }}</p>
        <div class="rule"></div>
      </div>

      <div id="trashList">
        <div v-if="!state.trash.length" class="trash-empty">
          回收站是空的。<br />删除的笔记会在这里停留 30 天。
        </div>
        <div v-for="t in items" :key="t.id" class="trash-row" :data-id="t.id">
          <div class="info">
            <div class="t">{{ t.title || '无标题' }}</div>
            <div class="m">
              <span>{{ displayDir(t.dir) }}</span>
              <span>删除于 {{ fullTime(t.deletedAt || '') }}</span>
              <span>{{ t.words }} 字</span>
            </div>
          </div>
          <span class="left" :class="{ warn: t.daysLeft <= 3 }">剩 {{ t.daysLeft }} 天</span>
          <div class="ops">
            <button class="mini-btn" data-act="restore" @click="restore(t.id)">恢复</button>
            <button class="mini-btn danger" data-act="destroy" @click="destroyTrash(t)">彻底删除</button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
