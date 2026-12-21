import { onBeforeUnmount, onMounted, ref } from 'vue'

/**
 * 手机 / 窄屏断点：与 styles.css 里的 `@media (max-width: 880px)` 保持一致，
 * 改一处必须同步另一处。
 */
export const MOBILE_QUERY = '(max-width: 880px)'

/** 读取当前是不是手机布局（无 matchMedia 的环境按桌面处理）。 */
function matchesMobile(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return false
  return window.matchMedia(MOBILE_QUERY).matches
}

/**
 * 当前是否手机布局（响应式）。模块加载时就先同步一次，
 * 这样编辑器在挂载（Vditor 初始化）时读到的已经是正确值，不会先按桌面跑一遍。
 */
export const isMobile = ref(matchesMobile())

/**
 * 在根组件里挂一次即可：监听断点变化并更新 `isMobile`，卸载时移除监听。
 * Topbar / Editor 都只读同一个 ref，避免重复建监听器。
 */
export function useViewportWatch(): void {
  let mq: MediaQueryList | null = null

  function onChange(e: MediaQueryListEvent): void {
    isMobile.value = e.matches
  }

  onMounted(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    mq = window.matchMedia(MOBILE_QUERY)
    isMobile.value = mq.matches
    // Safari < 14 只有 addListener；这里两套都兼容一下
    if (typeof mq.addEventListener === 'function') mq.addEventListener('change', onChange)
    else if (typeof (mq as MediaQueryList & { addListener?: (f: (e: MediaQueryListEvent) => void) => void }).addListener === 'function') {
      ;(mq as MediaQueryList & { addListener: (f: (e: MediaQueryListEvent) => void) => void }).addListener(onChange)
    }
  })

  onBeforeUnmount(() => {
    if (!mq) return
    if (typeof mq.removeEventListener === 'function') mq.removeEventListener('change', onChange)
    else if (typeof (mq as MediaQueryList & { removeListener?: (f: (e: MediaQueryListEvent) => void) => void }).removeListener === 'function') {
      ;(mq as MediaQueryList & { removeListener: (f: (e: MediaQueryListEvent) => void) => void }).removeListener(onChange)
    }
    mq = null
  })
}
