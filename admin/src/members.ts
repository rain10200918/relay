import { parsePrice, yuan } from './modelPricing.ts'

export interface User {
  id: string
  email: string
  name: string
  role: 'admin' | 'customer'
  created_at: string
  tenant_id: string
  enabled: boolean
  max_outstanding: number
  available_mu: number
  held_mu: number
  spent_mu: number
  key_count: number
}

export const scopeLabels: Record<string, string> = {
  catalog: '模型目录',
  files: '素材',
  tasks: '任务',
  billing: '账务',
}
export interface UserKey {
  id: string
  name: string
  prefix: string
  enabled: boolean
  scopes: string[]
  created_at: string
  expires_at?: string | null
  last_used_at?: string | null
  requests: number
  daily_limit: number
  today_requests: number
  limit_mu: number
  spent_mu: number
}

export const entryKinds = {
  debit: '手动扣减',
  credit: '余额入账',
  capture: '消费结算',
  refund: '退款',
  hold: '冻结',
  release: '解冻',
}
export interface Entry {
  seq: number
  kind: keyof typeof entryKinds
  amount_mu: number
  after_available_mu: number
  created_at: string
  task_id?: string | null
  reason?: string
}

export interface UserDetail {
  user: User
  keys: UserKey[]
  usage: Entry[]
}

export function money(mu: number) {
  return (mu < 0 ? '−' : '') + '¥' + yuan(Math.abs(mu))
}

export function time(value?: string | null) {
  if (!value) return '—'
  return new Date(value).toLocaleString('zh-CN', { hour12: false })
}

export function adjustment(amount: string, direction: 'credit' | 'debit', reason: string) {
  const mu = parsePrice(amount)
  if (!mu || !reason.trim() || Array.from(reason.trim()).length > 200) return
  return { delta_mu: direction === 'credit' ? mu : -mu, reason: reason.trim() }
}

export function concurrency(input: string) {
  if (!/^\d+$/.test(input)) return
  const n = Number(input)
  if (n >= 1 && n <= 10000) return n
}

export function keyStatus(key: Pick<UserKey, 'enabled' | 'expires_at'>, now = Date.now()) {
  if (!key.enabled) return '已停用'
  if (key.expires_at && Date.parse(key.expires_at) <= now) return '已过期'
  return '已启用'
}
