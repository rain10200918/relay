import { computed, reactive } from 'vue'
import { authorized, request } from './control'
import type { Health } from './pokoo'

export const providers = ['pokoo', 'starcreate'] as const
export type Source = (typeof providers)[number]

export interface PublicItem {
  id: string
  platform: string
  media: 'video' | 'image'
  name: string
  status: Health
  catalogAvailable?: boolean
  successRate?: number
  failRate?: number
  avgSeconds?: number
  windowLabel?: string
  buckets?: { status: Health; start?: string; end?: string; successRate?: number; avgSeconds?: number }[]
  note?: string
  resolutions?: string[]
  ratios?: string[]
  minDuration?: number
  maxDuration?: number
  durations?: number[]
  maxImages?: number
  maxAudios?: number
  maxVideos?: number
  prices?: { label: string; amount: number; unit: string }[]
}
export interface PublicReport {
  provider: Source
  fetchedAt: string
  updatedAt?: string
  warning?: string
  windowMinutes?: number
  bucketMinutes?: number
  items: PublicItem[]
}
export interface PublicFeed {
  provider: Source
  label: string
  url: string
  loading: boolean
  error: string
  report?: PublicReport
}

export const feeds = reactive<PublicFeed[]>([
  { provider: 'pokoo', label: 'Pokoo', url: 'https://pokoo.wiki/availability', loading: false, error: '' },
  {
    provider: 'starcreate',
    label: '星创 AI',
    url: 'https://starcreateai.com/model-availability',
    loading: false,
    error: '',
  },
])
export const loadingFeeds = computed(() => feeds.some((f) => f.loading))
export const liveFeeds = computed(() => feeds.filter((f) => !!f.report))

// The original local order/ledger workspace is explicitly isolated from provider observations.
// Using the non-hash query keeps it separate even when the Vue route changes.
export const lab = new URLSearchParams(location.search).get('lab') === '1'

async function readSource(feed: PublicFeed) {
  if (feed.loading) return
  feed.loading = true
  try {
    const next = await request<PublicReport>('availability/' + feed.provider)
    if (
      next.provider !== feed.provider ||
      !Array.isArray(next.items) ||
      !Number.isFinite(Date.parse(next.fetchedAt))
    )
      throw new Error('数据来源或更新时间异常')
    feed.report = next
    feed.error = ''
  } catch (e) {
    feed.report = undefined
    feed.error = e instanceof Error ? e.message : '无法获取上游公示'
  } finally {
    feed.loading = false
  }
}

export async function readFeeds(force = false) {
  if (!authorized.value || (!force && document.hidden)) return
  const now = Date.now()
  // Discard old observations before resuming a tab that slept or was hidden.
  for (const f of feeds) {
    if (f.report && now - Date.parse(f.report.fetchedAt) > 75_000) f.report = undefined
  }
  await Promise.all(feeds.map(readSource))
}
