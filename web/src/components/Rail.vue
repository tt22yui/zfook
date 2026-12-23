<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {
  createDir,
  foldAll,
  newDraft,
  openImport,
  refreshTree,
  state,
  toast,
  toggleTag,
  unfoldAll,
} from '../state'
import NoteTree from './NoteTree.vue'

const showDirInput = ref(false)
const dirName = ref('')
const dirInputRef = ref<HTMLInputElement | null>(null)

// 命令面板 / DirPop「新建目录…」通过 state.dirInputNonce 唤出顶部输入框（在当前目录下建目录）
watch(
  () => state.dirInputNonce,
  () => {
    showDirInput.value = true
    dirName.value = ''
    nextTick(() => dirInputRef.value?.focus())
  }
)

/** 目录搜索的防抖定时器：每敲一个字都打一次 /api/tree，而服务端每次都要全量读盘 */
const SEARCH_DEBOUNCE_MS = 180
let searchTimer: ReturnType<typeof setTimeout> | undefined

function onSearch() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    searchTimer = undefined
    refreshTree().catch(() => {})
  }, SEARCH_DEBOUNCE_MS)
}

onBeforeUnmount(() => {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = undefined
})

function onNew() {
  newDraft().catch((e: any) => toast('新建失败：' + (e?.message || e)))
}

function finishDir(ok: boolean) {
  if (!showDirInput.value) return
  const v = dirName.value.trim().replace(/^\/+|\/+$/g, '')
  showDirInput.value = false
  dirName.value = ''
  if (!ok || !v) return
  void createDir(v)
}

function toggleSettingsBtn() {
  state.settingsOpen = !state.settingsOpen
}
</script>

<template>
  <aside id="rail" aria-label="目录与笔记">
    <div class="rail-top">
      <div class="rail-brand">
        <svg class="brand-mark" viewBox="0 0 44 44" aria-hidden="true">
          <path d="M6 30 20 4h7L13 30z" fill="currentColor" opacity=".22" />
          <path d="M16 40 30 14h7L23 40z" fill="currentColor" opacity=".55" />
        </svg>
        <b>泽波笔记</b>
      </div>
      <span class="spacer"></span>
      <button
        class="icon-btn"
        id="importBtn"
        title="导入笔记"
        aria-label="导入笔记"
        @click.stop="openImport()"
      >
        <svg class="i"><use href="#i-import"></use></svg>
      </button>
      <button
        class="icon-btn"
        id="setBtn"
        title="设置"
        aria-label="设置"
        :aria-expanded="state.settingsOpen ? 'true' : 'false'"
        @click.stop="toggleSettingsBtn"
      >
        <svg class="i"><use href="#i-gear"></use></svg>
      </button>
      <button class="icon-btn rail-close" title="收起" aria-label="收起目录" @click="state.railOpen = false">
        <svg class="i"><use href="#i-x"></use></svg>
      </button>
    </div>

    <div class="rail-search">
      <svg class="i"><use href="#i-search"></use></svg>
      <input
        id="railSearch"
        v-model="state.railSearch"
        type="search"
        placeholder="搜索…"
        aria-label="搜索笔记"
        @input="onSearch"
      />
    </div>

    <div class="rail-new">
      <button class="new-btn" id="newBtn" @click="onNew">
        <svg class="i"><use href="#i-plus"></use></svg>
        新建笔记 <kbd>N</kbd>
      </button>
    </div>

    <div class="rail-scroll">
      <div class="tree-head">
        <span>目录</span>
        <span class="grow"></span>
        <button
          class="mini fold-btn"
          id="foldAllBtn"
          title="收起全部"
          aria-label="收起全部"
          @click="foldAll()"
        >
          <svg class="i"><use href="#i-chevrons-down-up"></use></svg>
        </button>
        <button
          class="mini fold-btn"
          id="unfoldAllBtn"
          title="展开全部"
          aria-label="展开全部"
          @click="unfoldAll()"
        >
          <svg class="i"><use href="#i-chevrons-up-down"></use></svg>
        </button>
      </div>

      <div v-if="showDirInput" class="dir-input">
        <svg class="i"><use href="#i-folder"></use></svg>
        <input
          ref="dirInputRef"
          id="newDirInput"
          v-model="dirName"
          placeholder="目录名，可用 / 分层"
          aria-label="新目录名"
          @keydown.enter.prevent="finishDir(true)"
          @keydown.esc.prevent="finishDir(false)"
          @blur="finishDir(true)"
        />
      </div>

      <div id="tree">
        <NoteTree v-if="state.roots.length" :nodes="state.roots" :depth="0" />
        <div v-else class="tree-empty">还没有目录。在目录上点 + 新建子目录。</div>
      </div>
    </div>

    <div class="tag-sect">
      <div class="tree-head">
        <svg class="i" style="width:12px;height:12px"><use href="#i-tag"></use></svg>
        <span>标签</span>
      </div>
      <div class="tag-cloud" id="tagCloud">
        <template v-if="state.tags.length">
          <button
            v-for="t in state.tags"
            :key="t.tag"
            class="tag"
            :data-tag="t.tag"
            :aria-pressed="state.prefs.tag === t.tag ? 'true' : 'false'"
            @click="toggleTag(t.tag)"
          >
            {{ t.tag }}<span class="n">{{ t.count }}</span>
          </button>
        </template>
        <span v-else style="font-size: 11px; color: var(--fg-mute)">暂无标签</span>
      </div>
    </div>
  </aside>
</template>
