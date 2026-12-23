import type { Note, NoteMeta, Prefs, SearchHit, TagCount, TrashItem, TreeNode } from './types'

export function encId(id: string): string {
  return id.split('/').map(encodeURIComponent).join('/')
}

/** 普通 JSON 请求的默认超时（毫秒） */
const DEFAULT_TIMEOUT_MS = 15000
/** 上传图片的超时（毫秒） */
const UPLOAD_TIMEOUT_MS = 120000
/** 后台生成 PDF 的超时（毫秒） */
const EXPORT_TIMEOUT_MS = 60000
/** 导入解析 / 落盘的超时（毫秒）：OneNote 大文件与批量子比较多，给足 */
const IMPORT_TIMEOUT_MS = 300000
/**
 * 浏览器对 keepalive 请求体有 64KiB 的硬上限（Fetch 规范：超过会被直接拒绝），
 * 留一点余量，超过就退回普通请求（宁可让浏览器可能在卸载时中断，也不要必然失败）。
 */
const KEEPALIVE_MAX_BYTES = 60 * 1024

/** 字符串的 UTF-8 字节数 */
function utf8Bytes(s: string): number {
  if (typeof TextEncoder !== 'undefined') return new TextEncoder().encode(s).length
  try {
    return encodeURIComponent(s).replace(/%[0-9A-F]{2}/gi, 'x').length
  } catch {
    return s.length * 3
  }
}

/** 统一的错误类型：带 HTTP 状态码，调用方可据此区分 404 / 413 等 */
export interface HttpError extends Error {
  status?: number
}

function timedOut(e: unknown): boolean {
  return !!e && (e as any).name === 'AbortError'
}

/** 造一个带超时的 fetch 控制器（环境不支持 AbortController 时退化为无超时） */
function makeAbort(ms: number): { signal?: AbortSignal; done: () => void } {
  if (typeof AbortController === 'undefined') return { done: () => {} }
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), ms > 0 ? ms : DEFAULT_TIMEOUT_MS)
  return { signal: controller.signal, done: () => clearTimeout(timer) }
}

async function req<T>(
  method: string,
  url: string,
  body?: unknown,
  opts?: { keepalive?: boolean; timeoutMs?: number }
): Promise<T> {
  const abort = makeAbort(opts?.timeoutMs ?? DEFAULT_TIMEOUT_MS)
  const init: RequestInit = { method, headers: {} }
  if (abort.signal) init.signal = abort.signal
  if (opts?.keepalive) init.keepalive = true
  if (body !== undefined) {
    ;(init.headers as Record<string, string>)['Content-Type'] = 'application/json'
    const payload = JSON.stringify(body)
    init.body = payload
    // 大正文（> 60KiB）不要走 keepalive：浏览器必然拒绝，反而一次都存不上
    if (opts?.keepalive && utf8Bytes(payload) > KEEPALIVE_MAX_BYTES) init.keepalive = false
  }
  try {
    let res: Response
    try {
      res = await fetch(url, init)
    } catch (e: any) {
      throw new Error(timedOut(e) ? '请求超时，请确认 zfook 正在运行' : '连接不上服务，请确认 zfook 正在运行')
    }
    let text = ''
    try {
      text = await res.text()
    } catch (e: any) {
      throw new Error(timedOut(e) ? '请求超时，请确认 zfook 正在运行' : '响应读取失败')
    }
    let data: any = null
    try {
      data = text ? JSON.parse(text) : null
    } catch {
      data = null
    }
    if (!res.ok) {
      const msg = data?.error?.message || `请求失败（${res.status}）`
      const err = new Error(msg) as HttpError
      err.status = res.status
      throw err
    }
    return data as T
  } finally {
    abort.done()
  }
}

export const api = {
  /** 上传单张图片，返回 /attachments/... 地址 */
  async uploadImage(file: File): Promise<string> {
    const fd = new FormData()
    fd.append('file', file, file.name || 'image')
    const abort = makeAbort(UPLOAD_TIMEOUT_MS)
    let res: Response
    let text = ''
    try {
      try {
        res = await fetch('/api/upload', { method: 'POST', body: fd, signal: abort.signal })
      } catch (e: any) {
        throw new Error(timedOut(e) ? '上传超时，请确认 zfook 正在运行' : '连接不上服务，请确认 zfook 正在运行')
      }
      try {
        text = await res.text()
      } catch (e: any) {
        throw new Error(timedOut(e) ? '上传超时，请确认 zfook 正在运行' : '上传失败')
      }
    } finally {
      abort.done()
    }
    let data: any = null
    try {
      data = text ? JSON.parse(text) : null
    } catch {
      data = null
    }
    if (!res.ok) {
      const err = new Error(data?.error?.message || `上传失败（${res.status}）`) as HttpError
      err.status = res.status
      throw err
    }
    if (!data?.url) throw new Error('上传失败')
    return data.url as string
  },
  /**
   * 后台生成 PDF：把当前 Markdown 正文交给服务端排版，返回 PDF 二进制。
   * 空笔记（400 empty_note）与渲染失败（500 pdf_failed）都抛中文错误信息。
   */
  async exportPdf(content: string, title = ''): Promise<Blob> {
    const abort = makeAbort(EXPORT_TIMEOUT_MS)
    try {
      let res: Response
      try {
        res = await fetch('/api/export/pdf', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ content, title }),
          signal: abort.signal,
        })
      } catch (e: any) {
        throw new Error(timedOut(e) ? '导出超时，请稍后重试' : '连接不上服务，请确认 zfook 正在运行')
      }
      if (!res.ok) {
        // 错误信息是 JSON（{error:{code,message}}）；不是 JSON 时用状态码兜底。
        // 兜底文案不带「导出失败」前缀：调用方（state.ts）会统一拼 toast('导出失败：' + msg)，
        // 否则会出现「导出失败：导出失败（500）」这样的重复前缀。
        let msg = `服务器内部错误（${res.status}）`
        try {
          const data = await res.json()
          const m = data?.error?.message
          if (typeof m === 'string' && m) msg = m
        } catch {
          /* 保持状态码兜底文案 */
        }
        const err = new Error(msg) as HttpError
        err.status = res.status
        throw err
      }
      try {
        return await res.blob()
      } catch (e: any) {
        throw new Error(timedOut(e) ? '导出超时，请稍后重试' : '导出失败')
      }
    } finally {
      abort.done()
    }
  },
  async health() {
    return req<{ ok: boolean; version: string }>('GET', '/api/health')
  },
  async tree(tag = '', q = '') {
    const qs = new URLSearchParams()
    if (tag) qs.set('tag', tag)
    if (q) qs.set('q', q)
    const suffix = qs.toString() ? `?${qs}` : ''
    const data = await req<{ roots: TreeNode[] }>('GET', `/api/tree${suffix}`)
    return data.roots || []
  },
  async getNote(id: string) {
    return req<Note>('GET', `/api/notes/${encId(id)}`)
  },
  async createNote(dir: string, content: string, tags: string[], title = '', keepalive = false) {
    return req<Note>('POST', '/api/notes', { dir, content, tags, title }, { keepalive })
  },
  async updateNote(id: string, content: string, tags: string[], title?: string, keepalive = false) {
    const body: Record<string, unknown> = { content, tags }
    if (title !== undefined) body.title = title
    return req<Note>('PUT', `/api/notes/${encId(id)}`, body, { keepalive })
  },
  async deleteNote(id: string) {
    return req<{ ok: boolean; note: NoteMeta }>('DELETE', `/api/notes/${encId(id)}`)
  },
  async moveNote(id: string, dir: string, index = 0) {
    return req<Note>('POST', '/api/notes/move', { id, dir, index })
  },
  async createDir(path: string) {
    return req<{ path: string }>('POST', '/api/dirs', { path })
  },
  async moveDir(path: string, parent: string, index = 0) {
    return req<{ path: string }>('POST', '/api/dirs/move', { path, parent, index })
  },
  async renameDir(path: string, to: string) {
    return req<{ path: string }>('PUT', `/api/dirs/${encId(path)}`, { to })
  },
  async deleteDir(path: string) {
    return req<{ ok: boolean }>('DELETE', `/api/dirs/${encId(path)}`)
  },
  async listNotes(params: { dir?: string; tag?: string; limit?: number } = {}) {
    const qs = new URLSearchParams()
    if (params.dir) qs.set('dir', params.dir)
    if (params.tag) qs.set('tag', params.tag)
    if (params.limit) qs.set('limit', String(params.limit))
    const data = await req<{ items: NoteMeta[]; nextCursor: string }>('GET', `/api/notes?${qs}`)
    return data.items || []
  },
  async trash() {
    const data = await req<{ items: TrashItem[] }>('GET', '/api/trash')
    return data.items || []
  },
  async restore(id: string) {
    return req<Note>('POST', '/api/trash/restore', { id })
  },
  async destroyTrash(id: string) {
    return req<{ ok: boolean }>('DELETE', `/api/trash/${encId(id)}`)
  },
  async search(q: string, limit = 20) {
    const data = await req<{ items: SearchHit[] }>('GET', `/api/search?q=${encodeURIComponent(q)}&limit=${limit}`)
    return data.items || []
  },
  async tags() {
    const data = await req<{ items: TagCount[] }>('GET', '/api/tags')
    return data.items || []
  },
  async getUI() {
    return req<Partial<Prefs> & Record<string, unknown>>('GET', '/api/ui')
  },
  async putUI(prefs: Prefs) {
    return req<{ ok: boolean }>('PUT', '/api/ui', prefs)
  },
  async reindex() {
    return req<{ ok: boolean }>('POST', '/api/reindex')
  },
  /**
   * 导入第一步：上传文件并解析成待导入清单（不落盘）。
   * paths 与 files 顺序一一对应，用于保留文件夹结构。
   */
  async importAnalyze(files: { path: string; file: File }[]): Promise<ImportAnalyzeResp> {
    const fd = new FormData()
    for (const f of files) {
      fd.append('files', f.file, f.file.name || 'file')
      fd.append('paths', f.path)
    }
    const abort = makeAbort(IMPORT_TIMEOUT_MS)
    let res: Response
    let text = ''
    try {
      try {
        res = await fetch('/api/import/analyze', { method: 'POST', body: fd, signal: abort.signal })
      } catch (e: any) {
        throw new Error(timedOut(e) ? '解析超时，请稍后重试或减少文件数量' : '连接不上服务，请确认 zfook 正在运行')
      }
      try {
        text = await res.text()
      } catch (e: any) {
        throw new Error(timedOut(e) ? '解析超时，请稍后重试或减少文件数量' : '解析失败')
      }
    } finally {
      abort.done()
    }
    let data: any = null
    try {
      data = text ? JSON.parse(text) : null
    } catch {
      data = null
    }
    if (!res.ok) {
      const err = new Error(data?.error?.message || `解析失败（${res.status}）`) as HttpError
      err.status = res.status
      throw err
    }
    return data as ImportAnalyzeResp
  },
  async importCommit(reqBody: ImportCommitReq): Promise<ImportCommitResp> {
    return req<ImportCommitResp>('POST', '/api/import/commit', reqBody, { timeoutMs: IMPORT_TIMEOUT_MS })
  },
}

export interface ImportItem {
  source: string
  format: 'one' | 'md' | 'txt'
  title: string
  dir: string
  chars: number
  images: number
  tags?: string[]
  status: 'ok' | 'error'
  error?: string
  size: number
  note?: string
}

export interface ImportAnalyzeResp {
  id: string
  items: ImportItem[]
  ignored: number
}

export interface ImportCommitReq {
  id: string
  targetDir: string
  conflict: 'rename' | 'skip'
  keepDirs: boolean
  keepMtime: boolean
}

export interface ImportResultItem {
  index: number
  id?: string
  status: 'created' | 'skipped' | 'error'
  title: string
  dir: string
  images: number
  reason?: string
}

export interface ImportCommitResp {
  results: ImportResultItem[]
  summary: { imported: number; skipped: number; failed: number }
}
