<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  clearCurrentNote,
  createDir,
  displayDir,
  expandPath,
  foldAll,
  focusCurrentNote,
  newDraft,
  openImport,
  persistPrefs,
  refreshTrash,
  refreshTree,
  state,
  toast,
  unfoldAll,
} from '../state'
import {
  FLY_MS,
  cancelBg,
  closePanel,
  importBg,
  isBgBusy,
  phaseLabel,
  restoreImportBackground,
  togglePanel,
  undoBgJob,
} from '../lib/importBg'
import NoteTree from './NoteTree.vue'
import ExportMenu from './ExportMenu.vue'
import { isMobile } from '../lib/viewport'

const showDirInput = ref(false)
const dirName = ref('')
const dirInputRef = ref<HTMLInputElement | null>(null)

// 命令面板「新建目录…」通过 state.dirInputNonce 唤出顶部输入框（在当前目录下建目录）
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

/** 侧栏收起：桌面端折叠整个侧栏（记忆到 prefs）；窄屏收起抽屉 */
function onCollapseRail() {
  if (isMobile.value) {
    state.railOpen = false
    return
  }
  state.prefs.railCollapsed = true
  persistPrefs()
}

/** 聚焦当前笔记：展开所在目录并把树里的当前笔记滚动到可视区 */
function onFocusNote() {
  void focusCurrentNote()
}

/* ---------------- 需求 3（方案 B）：树头刷新按钮 ---------------- */

/** 刷新图标旋转时长（约 700ms），期间不重复响应，避免连点打爆 /api/tree */
const REFRESH_SPIN_MS = 700
const treeRefreshing = ref(false)

async function onRefreshTree() {
  if (treeRefreshing.value) return
  treeRefreshing.value = true
  const spin = new Promise<void>((resolve) => window.setTimeout(resolve, REFRESH_SPIN_MS))
  let failed: unknown = null
  try {
    await refreshTree()
    await refreshTrash().catch(() => {})
  } catch (e) {
    failed = e
  }
  // 拉取很快时也让旋转走完 700ms，否则图标一闪而过看不见
  await spin
  treeRefreshing.value = false
  if (failed) toast('刷新目录失败：' + ((failed as any)?.message || String(failed)))
  else toast('目录已刷新')
}

/* ---------------- 需求 5（方案 B）：导入按钮三态 + 飞入 + 气泡 + 小面板 ---------------- */

const importBtnRef = ref<HTMLButtonElement | null>(null)
/** 气泡 / 小面板相对 #rail 的定位（水平跟着导入按钮，垂直落在「新建笔记」行下方） */
const anchor = reactive({ top: 150, right: 56 })

/** 小面板宽度兜底值（窄屏媒体查询会把实际宽度收窄，优先用实测 offsetWidth） */
const PANEL_W = 236
/** 气泡 / 面板与侧栏左右边缘的最小留白 */
const ANCHOR_GAP = 8

function btnCenter(el: Element): { x: number; y: number } {
  const r = el.getBoundingClientRect()
  return { x: r.left + r.width / 2, y: r.top + r.height / 2 }
}

/**
 * 气泡 / 小面板锚点：
 * - 垂直：落在「新建笔记」那一行（.rail-new）下方，既不压筛选框也不压新建笔记按钮
 *   （否则小面板会吃掉新建按钮的点击：面板自己 @mousedown.stop，点了既不新建也不收起）；
 * - 水平：右边缘对齐导入按钮，同时按面板实测宽度夹取，
 *   保证窄屏（多一个「收起」按钮）时整块面板仍在侧栏 / 视口内（left ≥ 8）。
 */
function syncAnchor() {
  const btn = importBtnRef.value
  const rail = document.getElementById('rail')
  if (!btn || !rail) return
  const br = btn.getBoundingClientRect()
  const rr = rail.getBoundingClientRect()
  const newRow = rail.querySelector('.rail-new') as HTMLElement | null
  const dropFrom = newRow ? newRow.getBoundingClientRect().bottom : br.bottom
  anchor.top = Math.round(dropFrom - rr.top + 6)
  const panel = document.getElementById('impPanel')
  const panelW = panel?.offsetWidth || PANEL_W
  const wantRight = Math.round(rr.right - br.right)
  // right 越大越靠左：上限 = 侧栏宽度 - 面板宽度 - 留白（否则面板左边缘会跑出侧栏被裁）
  const maxRight = Math.max(ANCHOR_GAP, Math.round(rr.width - panelW - ANCHOR_GAP))
  anchor.right = Math.min(Math.max(ANCHOR_GAP, wantRight), maxRight)
}

/** 按钮视觉态：upload / fly 期间后台任务还没真正开始，保持默认外观 */
const btnState = computed<'idle' | 'bg' | 'done'>(() => {
  if (importBg.phase === 'bg') return 'bg'
  if (importBg.phase === 'done') return 'done'
  return 'idle'
})

/** 进度环填充百分比（conic-gradient 的 --p） */
const ringPct = computed(() => Math.max(0, Math.min(100, Math.round(importBg.pct))))

const arrived = ref(false)
const attn = ref(false)

const btnTitle = computed(() => {
  if (btnState.value === 'bg') {
    const p = importBg.job?.progress
    const total = p?.total || 0
    const done = p?.done || 0
    const detail = total > 0 ? ` ${Math.min(done, total)}/${total}` : ''
    const text = importBg.cancelling ? '正在取消…' : phaseLabel(importBg.job?.status || '')
    return `后台导入中 · ${text}${detail} · 点击查看`
  }
  if (btnState.value === 'done') return '导入完成 · 目录已自动刷新'
  if (isBgBusy()) return '正在转入后台…'
  return '导入笔记（→ 根目录）'
})

const panelMeta = computed(() => {
  const dir = displayDir(importBg.targetDir)
  if (importBg.phase === 'done') {
    return `${dir} · 已导入 ${importBg.job?.summary?.imported ?? 0} 篇 · 目录已刷新`
  }
  const status = importBg.job?.status || ''
  const p = importBg.job?.progress
  const total = p?.total || 0
  const done = p?.done || 0
  const detail = total > 0 ? ` ${Math.min(done, total)}/${total}` : ''
  return `${dir} · ${importBg.cancelling ? '取消中' : phaseLabel(status)}${detail}`
})

const pctText = computed(() => (importBg.phase === 'done' ? '完成' : Math.round(importBg.pct) + '%'))

function onImportClick() {
  // 后台导入中 / 完成态：点按钮开关任务小面板（完成态里可看本次结果并撤销）
  if (importBg.phase === 'bg' || importBg.phase === 'done') {
    syncAnchor()
    togglePanel()
    return
  }
  // 上传中 / 飞入途中：通道已占用，按钮先不响应（互斥）
  if (importBg.phase === 'upload' || importBg.phase === 'fly') return
  // 空闲：打开导入弹窗（单页；上传成功自动关闭转后台）
  openImport()
}

async function onCancelBg() {
  await cancelBg()
}

const undoing = ref(false)

/** 完成态小面板：撤销本次导入（新建笔记整体移入回收站并刷新目录） */
async function onUndoBg() {
  if (undoing.value) return
  undoing.value = true
  try {
    const r = await undoBgJob()
    const currentId = state.note?.id || ''
    if (currentId && (r.ids || []).includes(currentId)) clearCurrentNote()
    await Promise.all([refreshTree().catch(() => {}), refreshTrash().catch(() => {})])
    toast(`已撤销本次导入，${r.trashed} 篇笔记已移入回收站`)
  } catch (e: any) {
    toast('撤销失败：' + (e?.message || e))
  } finally {
    undoing.value = false
  }
}

function onPanelClose() {
  closePanel()
}

/** 点面板外部收起小面板 */
function onDocMousedown(e: MouseEvent) {
  if (!importBg.panelOpen) return
  const t = e.target as HTMLElement | null
  if (!t) return
  if (t.closest('#impPanel') || t.closest('#importBtn')) return
  closePanel()
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && importBg.panelOpen) closePanel()
}

/**
 * 按钮「弹一下 + 脉冲扩散」。
 * 脉冲元素按按钮实测位置写死 px（挂在 .rail-top 内，它已 position:relative），
 * 避免 absolute inset:-2px 相对整条侧栏铺开（曾把边框扫过编辑器）。
 */
function popButton() {
  const btn = importBtnRef.value
  if (!btn) return
  arrived.value = false
  void btn.offsetWidth // 强制回流以重启动画
  arrived.value = true
  window.setTimeout(() => {
    arrived.value = false
  }, 520)
  const wrap = btn.parentElement
  if (!wrap) return
  const br = btn.getBoundingClientRect()
  const wr = wrap.getBoundingClientRect()
  const pulse = document.createElement('span')
  pulse.className = 'btn-pulse'
  pulse.style.left = Math.round(br.left - wr.left - 3) + 'px'
  pulse.style.top = Math.round(br.top - wr.top - 3) + 'px'
  pulse.style.width = Math.round(br.width + 6) + 'px'
  pulse.style.height = Math.round(br.height + 6) + 'px'
  wrap.appendChild(pulse)
  window.setTimeout(() => pulse.remove(), 700)
}

/** 互斥提示：按钮闪两下 */
function flashAttn() {
  const btn = importBtnRef.value
  if (!btn) return
  attn.value = false
  void btn.offsetWidth
  attn.value = true
  window.setTimeout(() => {
    attn.value = false
  }, 1400)
}

/** 飞入动画：文件胶囊从弹窗中心沿弧线飞进导入按钮（方案 B 带 2 个残影拖尾） */
function runFly() {
  const btn = importBtnRef.value
  if (!btn) return
  const from = importBg.flyFrom || btnCenter(btn)
  const to = btnCenter(btn)
  const dx = to.x - from.x
  const dy = to.y - from.y
  const len = Math.hypot(dx, dy) || 1
  let nx = -dy / len
  let ny = dx / len
  if (ny > 0) {
    nx = -nx
    ny = -ny
  }
  const curve = Math.min(130, len * 0.3) * 0.85
  const cx = dx * 0.52 + nx * curve
  const cy = dy * 0.52 + ny * curve

  const framesWith = (alphaMul: number): Keyframe[] => {
    const out: Keyframe[] = []
    const N = 10
    for (let i = 0; i <= N; i++) {
      const t = i / N
      const mt = 1 - t
      const x = 2 * mt * t * cx + t * t * dx
      const y = 2 * mt * t * cy + t * t * dy
      const scale = 1 - t * 0.82
      out.push({
        transform: `translate(${x.toFixed(2)}px, ${y.toFixed(2)}px) scale(${scale.toFixed(3)})`,
        opacity: (i === N ? 0.12 : 1) * alphaMul,
      })
    }
    return out
  }

  const makeCard = (alpha: number, ghost: boolean): HTMLDivElement => {
    const card = document.createElement('div')
    card.className = 'fly-card' + (ghost ? ' ghost' : '')
    card.innerHTML =
      '<span class="fly-ic"><svg class="i"><use href="#i-file"></use></svg></span><span class="fly-t"></span>'
    const label = card.querySelector('.fly-t')
    if (label) label.textContent = `${importBg.fileCount || 1} 个文件`
    card.style.left = '0px'
    card.style.top = '0px'
    card.style.opacity = '0'
    document.body.appendChild(card)
    const w = card.offsetWidth || 96
    const h = card.offsetHeight || 34
    card.style.left = from.x - w / 2 + 'px'
    card.style.top = from.y - h / 2 + 'px'
    card.style.opacity = String(alpha)
    return card
  }

  const drop = (el: HTMLElement) => el.remove()
  const base: KeyframeAnimationOptions = {
    duration: FLY_MS,
    easing: 'cubic-bezier(.42,0,.28,1)',
    fill: 'forwards',
  }

  const main = makeCard(1, false)
  if (typeof main.animate !== 'function') {
    drop(main)
    return
  }
  const mainAnim = main.animate(framesWith(1), base)
  mainAnim.finished.then(() => drop(main), () => drop(main))

  // 方案 B：2 个残影拖尾（错开 70ms / 140ms 跟着主卡飞）
  ;[70, 140].forEach((delay, i) => {
    const ghost = makeCard(0.42 - i * 0.14, true)
    if (typeof ghost.animate !== 'function') {
      drop(ghost)
      return
    }
    const ga = ghost.animate(framesWith(0.5 - i * 0.15), { ...base, delay })
    ga.finished.then(() => drop(ghost), () => drop(ghost))
  })
}

/* 阶段变化驱动视图：飞入 / 抵达 / 完成刷新 / 失败与取消提示 */
watch(
  () => importBg.flyAt,
  (t) => {
    if (t > 0) runFly()
  }
)

watch(
  () => importBg.arriveAt,
  (t) => {
    if (t > 0) popButton()
  }
)

watch(
  () => importBg.attnAt,
  (t) => {
    if (t > 0) flashAttn()
  }
)

/** 导入提示（原侧栏气泡）：统一改为页面底部 Toast；「查看」打开任务小面板 */
watch(
  () => importBg.bubbleAt,
  () => {
    syncAnchor()
    const kind = importBg.bubbleKind
    if (!importBg.bubble) return
    if (kind === 'enter') {
      toast(importBg.bubble, '查看', () => {
        syncAnchor()
        togglePanel()
      })
    } else if (kind === 'done') {
      toast(importBg.bubble)
    } else if (kind === 'bg') {
      toast(importBg.bubble, '查看', () => {
        syncAnchor()
        togglePanel()
      })
    }
  }
)

watch(
  () => importBg.panelOpen,
  (open) => {
    if (open) syncAnchor()
  }
)

/** 后台任务终态事件：自动刷新目录树 + 自动展开目标目录（不再需要用户点「完成」） */
watch(
  () => importBg.event.seq,
  () => {
    const ev = importBg.event
    if (ev.kind === 'done') {
      const dir = (ev.dir || '').trim()
      if (dir) expandPath(dir)
      // 根目录导入（dir 为空）：展开了哪些顶层目录由本次结果决定，逐个展开（含顶层目录本身）
      for (const r of importBg.job?.results || []) {
        if (r.status !== 'created' || !r.dir) continue
        const segs = r.dir.split('/')
        expandPath(segs[0])
        expandPath(r.dir)
      }
      persistPrefs()
      void refreshTree().catch(() => {})
      void refreshTrash().catch(() => {})
      return
    }
    if (ev.kind === 'failed') {
      toast('导入失败：' + (ev.msg || '未知原因'))
      return
    }
    if (ev.kind === 'cancelled') toast('已取消后台导入')
  }
)

// 导入弹窗开关同步给状态机：完成态要等弹窗关掉才静默复位
watch(
  () => state.importOpen,
  (open) => {
    importBg.dialogOpen = open
  }
)

onMounted(() => {
  syncAnchor()
  document.addEventListener('mousedown', onDocMousedown)
  document.addEventListener('keydown', onKeydown)
  window.addEventListener('resize', syncAnchor)
  // 刷新页面后若后台任务仍活跃：直接恢复按钮后台态 + 轮询
  void restoreImportBackground()
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocMousedown)
  document.removeEventListener('keydown', onKeydown)
  window.removeEventListener('resize', syncAnchor)
})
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
      <!-- 导出按钮（Markdown / PDF，均含图片）：与导入按钮并排 -->
      <ExportMenu />
      <!-- 需求 5：导入按钮三态（默认箭头 / 进度环 + 呼吸箭头 / 环变绿 + ✓） -->
      <button
        ref="importBtnRef"
        class="icon-btn imp-btn"
        :class="{ arrived, attn }"
        id="importBtn"
        :data-state="btnState"
        data-variant="B"
        :data-phase="importBg.phase"
        :style="{ '--p': ringPct }"
        :title="btnTitle"
        :aria-label="btnTitle"
        @click.stop="onImportClick"
      >
        <template v-if="btnState === 'idle'">
          <svg class="i"><use href="#i-import"></use></svg>
        </template>
        <template v-else-if="btnState === 'bg'">
          <span class="imp-ring"></span>
          <span class="imp-breathe"><svg class="i imp-arrow"><use href="#i-import"></use></svg></span>
        </template>
        <template v-else>
          <span class="imp-ring full"></span>
          <span class="imp-check"><svg class="i"><use href="#i-check"></use></svg></span>
        </template>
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
      <button
        class="icon-btn rail-collapse"
        id="railCollapseBtn"
        title="收起侧栏"
        aria-label="收起侧栏"
        @click.stop="onCollapseRail"
      >
        <svg class="i"><use href="#i-panel-left"></use></svg>
      </button>
      <button class="icon-btn rail-close" title="收起" aria-label="收起目录" @click="state.railOpen = false">
        <svg class="i"><use href="#i-x"></use></svg>
      </button>
    </div>

    <!-- 后台任务小面板（点导入按钮开关；同一时间仅 1 个任务） -->
    <div
      class="imp-panel"
      id="impPanel"
      :class="{ on: importBg.panelOpen }"
      role="dialog"
      aria-label="后台导入任务"
      :style="{ top: anchor.top + 'px', right: anchor.right + 'px' }"
      @mousedown.stop
    >
      <div class="p-head">
        <span class="p-dot" :class="{ ok: importBg.phase === 'done' }"></span>
        <span class="p-title">{{ importBg.phase === 'done' ? '导入完成' : '后台导入' }}</span>
        <span class="p-pct" id="impPanelPct">{{ pctText }}</span>
        <button class="p-x" type="button" title="收起" aria-label="收起" @click.stop="onPanelClose">
          <svg class="i"><use href="#i-x"></use></svg>
        </button>
      </div>
      <div class="p-bar"><i :style="{ width: ringPct + '%' }"></i></div>
      <div class="p-meta" id="impPanelMeta">{{ panelMeta }}</div>
      <div class="p-files">
        <span v-for="f in importBg.fileNames" :key="f" class="p-file">{{ f }}</span>
        <span class="p-file" id="impPanelCount">共 {{ importBg.fileCount }} 个文件</span>
      </div>
      <div class="p-foot">
        <button
          v-if="importBg.phase !== 'done'"
          class="plain-btn p-cancel"
          type="button"
          id="impPanelCancel"
          :disabled="importBg.cancelling"
          @click.stop="onCancelBg"
        >
          {{ importBg.cancelling ? '取消中…' : '取消任务' }}
        </button>
        <button
          v-else
          class="plain-btn p-cancel"
          type="button"
          id="impPanelUndo"
          :disabled="undoing"
          @click.stop="onUndoBg"
        >
          {{ undoing ? '撤销中…' : '撤销本次导入' }}
        </button>
        <span class="p-tip">{{ importBg.phase === 'done' ? '已自动刷新目录' : '同时仅 1 个任务' }}</span>
      </div>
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
      <!-- 需求 3（方案 B）：刷新靠标题 —— 刷新 ｜ …… 收起全部 / 展开全部 -->
      <div class="tree-head">
        <span>目录</span>
        <button
          class="mini fold-btn refresh-btn"
          id="refreshTreeBtn"
          :class="{ spinning: treeRefreshing }"
          title="刷新目录"
          aria-label="刷新目录"
          :aria-busy="treeRefreshing ? 'true' : 'false'"
          @click="onRefreshTree"
        >
          <svg class="i"><use href="#i-refresh"></use></svg>
        </button>
        <button
          class="mini fold-btn"
          id="focusNoteBtn"
          title="聚焦当前笔记"
          aria-label="聚焦当前笔记"
          @click="onFocusNote"
        >
          <svg class="i"><use href="#i-locate"></use></svg>
        </button>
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

      <div id="tree" :class="{ 'tree-refreshing': treeRefreshing }">
        <NoteTree
          v-if="state.roots.length || state.rootNotes.length"
          :nodes="state.roots"
          :root-notes="state.rootNotes"
          :depth="0"
        />
        <div v-else class="tree-empty">根目录下还没有内容，点上方「新建笔记」或「新建目录」开始。</div>
      </div>
    </div>
  </aside>
</template>
