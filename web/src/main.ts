import { createApp } from 'vue'
import 'vditor/dist/index.css'
import './styles.css'
import App from './App.vue'
import { boot, toast } from './state'

declare global {
  interface Window {
    /** index.html 内联启动画面的收尾钩子：就绪后淡出，未展示则直接移除 */
    __zfSplashDone?: () => void
  }
}

const app = createApp(App)
app.config.errorHandler = (err) => {
  console.error(err)
  toast('出错了：' + ((err as Error)?.message || err))
}
app.mount('#app')

boot()
  .catch((e) => {
    console.error(e)
    toast('启动失败：' + (e?.message || e))
  })
  .finally(() => {
    try {
      window.__zfSplashDone?.()
    } catch {
      /* 启动画面收尾失败不影响应用 */
    }
  })
