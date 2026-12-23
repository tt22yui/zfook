<script setup lang="ts">
import { state } from '../state'

function close() {
  state.aboutOpen = false
}
</script>

<template>
  <div
    class="overlay"
    id="about"
    :class="{ open: state.aboutOpen }"
    role="dialog"
    aria-modal="true"
    aria-label="关于泽波笔记"
    @mousedown.self="close"
  >
    <div class="sheet">
      <h2>关于泽波笔记</h2>
      <p class="lead">v{{ state.version }} · 纯 Markdown 落盘 · 单机自用的极简速记本</p>
      <p class="about-desc">
        正文就是 <code>/data</code> 下的 <code>.md</code> 文件，文件是唯一真相源；外观、自动保存与回收站在设置里调整。
      </p>

      <h3>快捷键</h3>
      <div class="kbd-table">
        <span>新建笔记</span><code>N</code>
        <span>搜索 / 命令</span><code>Ctrl K</code>
        <span>源码模式</span><code>Ctrl E</code>
        <span>复制行</span><code>Ctrl D</code>
        <span>立即保存</span><code>Ctrl S</code>
        <span>设置</span><code>Ctrl ,</code>
        <span>加粗 / 斜体</span><code>Ctrl B / Ctrl I</code>
        <span>关闭浮层</span><code>Esc</code>
      </div>

      <div style="display: flex; justify-content: flex-end; margin-top: 20px">
        <button class="plain-btn" id="aboutClose" @click="close">关闭</button>
      </div>
    </div>
  </div>
</template>
