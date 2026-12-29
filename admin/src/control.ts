import { computed, ref, shallowRef } from 'vue'
import { Message } from '@arco-design/web-vue'
import type { User } from './members'
import type { Overview } from './domain'

export const data = shallowRef<Overview>()
export const error = ref('')
export const operator = shallowRef<User>()
export const authorized = computed(() => operator.value?.role === 'admin' && operator.value.enabled === true)
export const newRecoveryCode = ref('')
let sessionVersion = 0
const events =
  typeof window !== 'undefined' && typeof BroadcastChannel !== 'undefined'
    ? new BroadcastChannel('relay.admin.logout')
    : null
events?.addEventListener('message', () => endSession(false))

export function endSession(notify = true) {
  sessionVersion++
  current++
  operator.value = undefined
  data.value = undefined
  error.value = ''
  refreshed.value = ''
  updating.value = false
  writing.value = false
  newRecoveryCode.value = ''
  if (notify) events?.postMessage('logout')
}

export class ControlError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}
export const updating = ref(false)
export const writing = ref(false)
export const refreshed = ref('')
export const mode = computed(() =>
  data.value?.mode === 'live' ? '真实渠道' : data.value?.mode === 'mock' ? '本地模拟' : '环境未确认',
)
// Retire the old browser-stored operator token without ever sending it again.
try {
  sessionStorage.removeItem('relay.ops')
} catch {
  // Storage may be disabled.
}
let current = 0

const accessPaths = new Set(['auth/login', 'auth/me', 'auth/reset'])

export async function request<T>(url: string, post = false, body?: object): Promise<T> {
  if (!authorized.value && !accessPaths.has(url)) throw new ControlError(401, '请先登录')
  const version = sessionVersion
  const response = await fetch('/control/' + url, {
    method: post ? 'POST' : 'GET',
    cache: 'no-store',
    credentials: 'same-origin',
    headers: {
      ...(post ? { 'Content-Type': 'application/json' } : {}),
    },
    body: post ? JSON.stringify(body ?? {}) : undefined,
    signal: AbortSignal.timeout(post ? 30000 : 15000),
  })
  const result = await response.json().catch(() => null)
  if (version !== sessionVersion) throw new Error('会话已变更')
  if (response.status === 401 && authorized.value) endSession(false)
  if (!response.ok || !result)
    throw new ControlError(response.status, result?.error?.message || '请求失败 (' + response.status + ')')
  return result
}

export async function refresh(force = false) {
  if (!authorized.value || (!force && (document.hidden || updating.value || writing.value))) return
  const sequence = ++current
  updating.value = true
  try {
    const next = await request<Overview>('overview')
    if (current !== sequence) return
    data.value = { ...next, models: next.models ?? [], orders: next.orders ?? [] }
    refreshed.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
    error.value = ''
  } catch (e) {
    if (current === sequence) error.value = e instanceof Error ? e.message : '读取失败'
  } finally {
    if (current === sequence) updating.value = false
  }
}

export async function change(action: 'channel' | 'sync' | 'reconcile', body?: object) {
  if (writing.value) return false
  writing.value = true
  current++
  try {
    const result = await request<{ message: string }>(action, true, body)
    Message.success(result.message || '已保存')
    return true
  } catch (e) {
    Message.error(e instanceof Error ? e.message : '操作失败，请刷新复核')
    return false
  } finally {
    await refresh(true)
    writing.value = false
  }
}

export const quote = (body: { platform: string; duration: number; video_ms: number[] }) =>
  request<{ data: import('./domain').Quote[] }>('quote', true, body)

export const pokooAvailability = () => request<import('./pokoo').Availability>('pokoo/availability')
