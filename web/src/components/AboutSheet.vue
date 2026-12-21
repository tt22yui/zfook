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

      <h3>这一版有什么</h3>
      <ul>
        <li>左侧是<b>分级目录树</b>，可展开折叠、可新建目录</li>
        <li>没有登录：单机自用，打开就是笔记；访问控制交给内网与反代</li>
        <li>元信息行内有<b>标题栏</b>：新建时标题为空，保存时若仍为空则取正文首个非空行前 30 字作为标题；浏览器标签页标题同步显示笔记标题</li>
        <li>保存是<b>周期制</b>：每 5 分钟自动保存（设置里可配 1/5/10/30）+ 离开笔记 / 切后台 / Ctrl+S 立即写盘</li>
        <li>新建笔记<b>为空不落盘</b>：没写标题也没写正文，切走即丢弃</li>
        <li>删除改为<b>回收站 30 天</b>，可恢复；彻底删除需二次确认</li>
        <li>编辑器是 <b>Vditor IR</b>（即时渲染），静态资源本地化，<b>禁 CDN</b></li>
        <li>图片按钮选图或粘贴截图，自动上传到 <code>attachments/YYYY/MM/</code> 并插入</li>
        <li>顶栏中间是 <b>Markdown 工具条</b>；外观、自动保存与回收站收进<b>设置</b>（Ctrl ,）</li>
      </ul>

      <h3>数据在哪</h3>
      <ul>
        <li>正文是 <code>/data</code> 下的 <code>.md</code> 文件，<b>文件是唯一真相源</b>；SQLite 只是可丢弃、可重建的索引</li>
        <li>界面偏好（主题、折叠状态、最后打开的笔记）存在 <code>/data/.ui.json</code>，换设备也跟着走</li>
        <li>回收站存在 <code>/data/.trash/</code>；附件在 <code>/data/attachments/</code></li>
        <li>不做文件监听：应用是唯一写入口，外部改动后重启或调一次 <code>/api/reindex</code></li>
      </ul>

      <h3>快捷键</h3>
      <div class="kbd-table">
        <span>新建笔记</span><code>N</code>
        <span>搜索 / 命令</span><code>Ctrl K</code>
        <span>源码模式</span><code>Ctrl E</code>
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
