export class ApiError extends Error {
  constructor(message: string, public status: number, public code = '') { super(message) }
}

export interface ApiOptions extends Omit<RequestInit, 'body'> { body?: unknown }
interface SessionHooks { epoch: () => number; unauthorized: (epoch: number) => void }
let sessionHooks: SessionHooks | undefined

export function setSessionHooks(hooks: SessionHooks): void { sessionHooks = hooks }

const statusMessages: Record<number, string> = {
  400: '提交的内容或参数不正确，请检查后重试。',
  401: '登录状态无效或已过期，请重新登录。',
  403: '你没有权限执行此操作。',
  404: '内容不存在或已被删除。',
  409: '内容状态已变化，请刷新后重试。',
  410: '这份列表已过期，请刷新后重新浏览。',
  413: '上传内容过大，请缩小文件后重试。',
  429: '操作过于频繁，请稍后再试。',
}

export function errorMessage(error: unknown, fallback = '操作失败，请稍后重试。'): string {
  return error instanceof Error && /[\u3400-\u9fff]/.test(error.message) ? error.message : fallback
}

export function isAbort(error: unknown): boolean {
  return typeof error === 'object' && error !== null && 'name' in error && error.name === 'AbortError'
}

export async function api<T = void>(path: string, options: ApiOptions = {}): Promise<T> {
  const epoch = sessionHooks?.epoch()
  const headers = new Headers(options.headers)
  const { body, ...rest } = options
  let payload: BodyInit | undefined
  if (body !== undefined) {
    if (body instanceof FormData || body instanceof Blob || body instanceof ArrayBuffer || ArrayBuffer.isView(body)) payload = body as BodyInit
    else { headers.set('Content-Type', 'application/json'); payload = JSON.stringify(body) }
  }
  let response: Response
  try {
    response = await fetch('/api/v1' + path, { ...rest, headers, body: payload, credentials: 'same-origin' })
  } catch (error) {
    if (isAbort(error)) throw error
    throw new ApiError('网络连接失败，请检查网络或稍后重试。', 0, 'network')
  }
  let data: unknown
  try { data = response.status === 204 ? undefined : await response.json() }
  catch { data = undefined }
  if (!response.ok) {
    const detail = data as { error?: { message?: string; code?: string } } | undefined
    const message = detail?.error?.message
    if (response.status === 401 && !path.startsWith('/auth/') && epoch !== undefined) sessionHooks?.unauthorized(epoch)
    throw new ApiError(message && /[\u3400-\u9fff]/.test(message) ? message : statusMessages[response.status] || '服务暂时不可用，请稍后重试。', response.status, detail?.error?.code)
  }
  if (data === undefined && response.status !== 204) throw new ApiError('服务返回了无效数据，请稍后重试。', response.status)
  return data as T
}
