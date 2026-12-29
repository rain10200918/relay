import { computed, ref, shallowRef } from 'vue'
import { Message } from '@arco-design/web-vue'
import type { Overview } from './domain'

export const data = shallowRef<Overview>()
export const samples = shallowRef<{ at: number; count: number }[]>([])
export const error = ref('')
export const authorized = ref(true)
export const updating = ref(false)
export const writing = ref(false)
export const refreshed = ref('')
export const mode = computed(() => (data.value?.mode === 'live' ? '真实渠道' : '本地模拟'))
const tokenKey = 'relay.ops'
let current = 0

async function request<T>(url: string, post = false, body?: object): Promise<T> {
  const token = sessionStorage.getItem(tokenKey)
  const response = await fetch('/control/' + url, {
    method: post ? 'POST' : 'GET',
    cache: 'no-store',
    headers: {
      ...(token ? { Authorization: 'Bearer ' + token } : {}),
      ...(body ? { 'Content-Type': 'application/json' } : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
    signal: AbortSignal.timeout(post ? 30000 : 15000),
  })
  if (response.status === 401 || response.status === 403) {
    data.value = undefined
    authorized.value = false
    sessionStorage.removeItem(tokenKey)
  }
  const result = await response.json().catch(() => null)
  if (!response.ok || !result) throw new Error(result?.error?.message || '请求失败 (' + response.status + ')')
  return result
}

export async function refresh(force = false) {
  if (!force && (document.hidden || updating.value || writing.value || !authorized.value)) return
  const sequence = ++current
  updating.value = true
  try {
    const next = await request<Overview>('overview')
    if (current !== sequence) return
    data.value = { ...next, models: next.models ?? [], orders: next.orders ?? [] }
    const at = Date.now()
    samples.value = next.poll_history?.length ? next.poll_history : [
      ...samples.value.filter((p) => at - p.at < 900000 && at - p.at > 3000),
      { at, count: next.channel.poll_used },
    ]
    authorized.value = true
    refreshed.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
    error.value = ''
  } catch (e) {
    if (current === sequence) error.value = e instanceof Error ? e.message : '读取失败'
  } finally {
    if (current === sequence) updating.value = false
  }
}

export function login(token: string) {
  sessionStorage.setItem(tokenKey, token.trim())
  return refresh(true)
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
