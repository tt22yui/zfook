export const pad = (n: number) => (n < 10 ? '0' : '') + n

export function hhmm(d: Date | string): string {
  const dt = typeof d === 'string' ? new Date(d) : d
  return pad(dt.getHours()) + ':' + pad(dt.getMinutes())
}

export function when(isoStr: string): string {
  const d = new Date(isoStr)
  const now = new Date()
  if (d.toDateString() === now.toDateString()) return hhmm(d)
  const y = new Date(now)
  y.setDate(y.getDate() - 1)
  if (d.toDateString() === y.toDateString()) return '昨天'
  return d.getMonth() + 1 + '月' + d.getDate() + '日'
}

export function fullTime(isoStr: string): string {
  const d = new Date(isoStr)
  return (
    d.getFullYear() +
    '-' +
    pad(d.getMonth() + 1) +
    '-' +
    pad(d.getDate()) +
    ' ' +
    hhmm(d)
  )
}

export function words(s: string): number {
  return (s || '').replace(/\s/g, '').length
}

export function escHTML(s: string): string {
  return String(s).replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c] as string))
}

export function dirOf(id: string): string {
  const i = id.lastIndexOf('/')
  return i < 0 ? '' : id.slice(0, i)
}

export function baseOf(id: string): string {
  return id.slice(id.lastIndexOf('/') + 1)
}

/** 标题 = 正文第一个非空行，剥掉 Markdown 标记后的纯文本 */
export function titleOf(content: string): string {
  const first =
    (content || '')
      .split('\n')
      .map((x) => x.trim())
      .filter(Boolean)[0] || ''
  const plain = first
    .replace(/^#{1,6}\s+/, '')
    .replace(/^>\s?/, '')
    .replace(/^([-*+]|\d+\.)\s+(?:\[[ xX]\]\s*)?/, '')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\*\*([^*]*)\*\*/g, '$1')
    .replace(/\*([^*]*)\*/g, '$1')
    .replace(/~~([^~]*)~~/g, '$1')
    .replace(/`([^`]*)`/g, '$1')
    .trim()
  return plain || '无标题'
}

/** 标题为空时从正文首行回填的最大字符数（与后端 store.TitleMaxRunes 一致） */
export const TITLE_MAX = 30

/** 标题为空时的回退：正文第一个非空行剥掉 Markdown 标记后的前 30 个字符 */
export function deriveTitle(content: string): string {
  const p = titleOf(content)
  if (p === '无标题') return p
  return Array.from(p).slice(0, TITLE_MAX).join('')
}

/** 有效标题：已有独立标题优先，空标题回退正文首行前 30 字 */
export function effectiveTitle(title: string | undefined | null, content: string): string {
  const t = (title || '').trim()
  return t || deriveTitle(content)
}

/**
 * 把标题清洗成可用作下载文件名的形式。
 * 去掉 Windows / Unix 都不允许的 `\ / : * ? " < > |` 与控制字符（换成空格），
 * 合并多余空白并 trim；清洗后为空则回退「无标题」。
 */
export function safeFileName(name: string): string {
  const cleaned = String(name || '')
    .replace(/[\\/:*?"<>|\u0000-\u001f\u007f]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
  return cleaned || '无标题'
}

/** 从正文里提取 #标签（用于标签编辑器与显示） */
export function extractInlineTags(content: string): string[] {
  const out: string[] = []
  const re = /(?:^|[\s(（>：:])#([\p{L}\p{N}_\-]+)/gu
  let m: RegExpExecArray | null
  while ((m = re.exec(content))) {
    if (m[1] && !out.includes(m[1])) out.push(m[1])
  }
  return out
}
