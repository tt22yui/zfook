import type { Note, NoteMeta, Prefs, SearchResponse, TrashItem, TreeNode, TreeResponse } from './types'

export function encId(id: string): string {
  return id.split('/').map(encodeURIComponent).join('/')
}

/** 普通 JSON 请求的默认超时（毫秒） */
const DEFAULT_TIMEOUT_MS = 15000
/** 上传图片的超时（毫秒） */
const UPLOAD_TIMEOUT_MS = 120000
/** 后台生成 PDF 的超时（毫秒） */
const EXPORT_TIMEOUT_MS = 60000
/** 导入上传的超时（毫秒）：大 OneNote 包 + 慢网络，给足 10 分钟（解析在后台继续，不占请求） */
const IMPORT_UPLOAD_TIMEOUT_MS = 600000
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
  /**
   * 目录树：服务端返回单根形态 {"root": TreeNode}，这里直接返回 root 节点（拿不到时 null）。
   * 调用方（state.ts）再拆成 roots = root.dirs 与 rootNotes = root.notes。
   */
  async tree(q = ''): Promise<TreeNode | null> {
    const qs = new URLSearchParams()
    if (q) qs.set('q', q)
    const suffix = qs.toString() ? `?${qs}` : ''
    const data = await req<TreeResponse>('GET', `/api/tree${suffix}`)
    return data?.root || null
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
    return req<{ ok: boolean; trashed: number }>('DELETE', `/api/dirs/${encId(path)}`)
  },
  /** 手动清理未被任何笔记引用的图片附件（保护期内的新图会跳过） */
  async cleanupAttachments() {
    return req<{ ok: boolean; removed: number; freed: number; skipped: number }>(
      'POST',
      '/api/attachments/cleanup'
    )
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
  async search(q: string, limit = 20, scope: 'all' | 'title' | 'body' = 'all'): Promise<SearchResponse> {
    const qs = new URLSearchParams()
    qs.set('q', q)
    qs.set('limit', String(limit))
    if (scope && scope !== 'all') qs.set('scope', scope)
    const data = await req<{ items?: SearchResponse['items']; total?: number }>('GET', `/api/search?${qs}`)
    return { items: data.items || [], total: typeof data.total === 'number' ? data.total : (data.items || []).length }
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
   * 导入第一步：上传文件，落盘后立刻返回任务号（后台 worker 继续解析并写入笔记）。
   * FormData 字段顺序有约定：每个文件先 paths 再 files，最后是选项字段（服务端按队列配对）。
   * 用 XHR 是为了拿到上传进度（fetch 读不到 upload progress）。
   */
  importCreateJob(
    files: { path: string; file: File }[],
    options: ImportJobOptions,
    onProgress?: (percent: number) => void
  ): Promise<{ id: string }> {
    return new Promise((resolve, reject) => {
      const fd = new FormData()
      for (const f of files) {
        fd.append('paths', f.path)
        fd.append('files', f.file, f.file.name || 'file')
      }
      fd.append('targetDir', options.targetDir ?? '')
      fd.append('conflict', options.conflict)
      fd.append('keepDirs', options.keepDirs ? '1' : '0')
      fd.append('keepMtime', options.keepMtime ? '1' : '0')

      const xhr = new XMLHttpRequest()
      xhr.open('POST', '/api/import/jobs')
      xhr.timeout = IMPORT_UPLOAD_TIMEOUT_MS
      if (onProgress) {
        xhr.upload.onprogress = (e: ProgressEvent) => {
          if (!e.lengthComputable || e.total <= 0) return
          onProgress(Math.max(0, Math.min(100, Math.round((e.loaded / e.total) * 100))))
        }
      }
      xhr.onload = () => {
        let data: any = null
        try {
          data = xhr.responseText ? JSON.parse(xhr.responseText) : null
        } catch {
          data = null
        }
        if (xhr.status >= 200 && xhr.status < 300 && typeof data?.id === 'string' && data.id) {
          if (onProgress) onProgress(100)
          resolve({ id: data.id as string })
          return
        }
        const err = new Error(data?.error?.message || `上传失败（${xhr.status}）`) as HttpError
        err.status = xhr.status
        reject(err)
      }
      xhr.onerror = () => reject(new Error('连接不上服务，请确认 zfook 正在运行'))
      xhr.ontimeout = () => reject(new Error('上传超时，请稍后重试或减少文件数量'))
      xhr.onabort = () => reject(new Error('上传已取消'))
      xhr.send(fd)
    })
  },
  /** 读取导入任务状态（进度 / 结果）。 */
  async importGetJob(id: string): Promise<ImportJob> {
    return req<ImportJob>('GET', `/api/import/jobs/${encodeURIComponent(id)}`)
  },
  /** 当前还在排队/处理中的导入任务（用于刷新页面后恢复进度显示）。 */
  async importActiveJobs(): Promise<ImportJobSummary[]> {
    const data = await req<{ jobs: ImportJobSummary[] }>('GET', '/api/import/jobs?active=1')
    return data.jobs || []
  },
  /** 取消导入任务（排队/解析/写入中都生效）。 */
  async importCancelJob(id: string): Promise<ImportJob> {
    return req<ImportJob>('POST', `/api/import/jobs/${encodeURIComponent(id)}/cancel`)
  },
  /** 撤销本次导入：把新建的笔记整体移入回收站（幂等）。 */
  async importUndoJob(id: string): Promise<{ ok: boolean; trashed: number; ids: string[] }> {
    return req<{ ok: boolean; trashed: number; ids: string[] }>(
      'POST',
      `/api/import/jobs/${encodeURIComponent(id)}/undo`
    )
  },
}

export interface ImportJobOptions {
  targetDir: string
  conflict: 'rename' | 'skip'
  keepDirs: boolean
  keepMtime: boolean
}

export interface ImportProgress {
  done: number
  total: number
  current: string
  message?: string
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

/** 导入任务状态：queued → parsing → committing → done，另有 failed / cancelled。 */
export type ImportJobStatus = 'queued' | 'parsing' | 'committing' | 'done' | 'failed' | 'cancelled'

export interface ImportJobSummary {
  id: string
  createdAt: string
  updatedAt: string
  status: ImportJobStatus
  phase: string
  progress: ImportProgress
  options: ImportJobOptions
  summary: { imported: number; skipped: number; failed: number }
  error?: string
  undone: boolean
}

export interface ImportJob extends ImportJobSummary {
  results: ImportResultItem[]
}
