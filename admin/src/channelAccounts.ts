import type { PublicItem, Source } from './publicStatus'

// Only the display-safe response. A new secret never belongs on the account object.
export interface Account {
  id: string
  provider: Source
  name: string
  mask: string
  syncing: boolean
  checkedAt?: string
  nextSyncAt?: string
  authenticated: boolean
  warnings?: string[]
  errors?: string[]
  balance?: { amount: string; unit: string; cny?: string }
  catalogSource?: 'public' | 'account'
  items?: PublicItem[]
}
export interface AccountList {
  accounts: Account[]
}

export function credentialError(name: string, key: string) {
  if (!name || [...name].length > 40) return '请填写 1 至 40 个字的密钥别名'
  if (!/^[!-~]{12,512}$/.test(key)) return '请粘贴完整的 API Key，不含空格或 Bearer 前缀'
  if (name.includes(key)) return '请勿将 API Key 写入别名'
  return ''
}

export function accountState(a: Account) {
  if (a.syncing) return { label: '同步中', tone: 'processing' }
  if (a.errors?.length)
    return a.authenticated ? { label: '部分同步失败', tone: 'warn' } : { label: '同步失败', tone: 'bad' }
  if (a.authenticated) return { label: '已验证', tone: 'good' }
  return { label: a.checkedAt ? '密钥未验证' : '等待同步', tone: '' }
}

export function catalogOnly(item: PublicItem) {
  return item.status === 'unknown' && item.catalogAvailable === true
}

export function catalogSummary(a: Account) {
  if (a.syncing) return '正在读取模型'
  if (!a.items?.length) return '未获取模型'
  const source = a.catalogSource === 'account' ? '账户' : '公示'
  const status = a.items.filter((m) => m.status !== 'unknown')
  const available = status.filter((m) => m.status === 'available').length
  const listed = a.items.filter(catalogOnly).length
  const unknown = a.items.length - status.length - listed
  const detail = [`${source}型号 ${a.items.length}`]
  if (status.length) detail.push(`可用 ${available}`)
  if (listed) detail.push(`目录可用 ${listed}`)
  if (unknown) detail.push(`状态未知 ${unknown}`)
  return detail.join(' · ')
}
