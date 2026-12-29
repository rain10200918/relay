<script setup lang="ts">
import { computed, nextTick, onMounted, ref, shallowRef } from 'vue'
import { useRoute, onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { Message } from '@arco-design/web-vue'
import { ArrowLeft, Gauge, KeyRound, RefreshCw, ScrollText, Wallet, X } from '@lucide/vue'
import { ControlError, request } from './control'
import {
  adjustment,
  concurrency,
  entryKinds,
  keyStatus,
  money,
  scopeLabels,
  time,
  type User,
  type UserDetail,
  type UserKey,
} from './members'

const props = defineProps<{ id: string }>()
const route = useRoute()
const endpoint = 'users/' + encodeURIComponent(props.id)
const detail = shallowRef<UserDetail>()
const user = computed(() => detail.value?.user)
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const problem = ref('')
const dialog = ref<HTMLDialogElement>()
const actions = { limit: '修改并发上限', toggle: '更改用户状态', adjust: '调整余额', revoke: '吊销 API Key' }
type Action = keyof typeof actions
const action = ref<Action>('limit')
const selected = ref<UserKey>()
const maximum = ref('')
const amount = ref('')
const direction = ref<'credit' | 'debit'>('credit')
const reason = ref('')
const adjustmentData = computed(() => adjustment(amount.value, direction.value, reason.value))
const pending = shallowRef<{ request_id: string; delta_mu: number; reason: string }>()
const confirmText = computed(() => {
  if (saving.value) return '保存中…'
  if (pending.value) return '重试原调账'
  if (action.value === 'revoke') return '确认吊销'
  if (action.value === 'adjust') return '确认调账'
  if (action.value === 'toggle') return user.value?.enabled ? '确认停用' : '确认启用'
  return '确认修改'
})
const valid = computed(() => {
  if (!user.value) return false
  if (action.value === 'limit')
    return !!concurrency(maximum.value) && concurrency(maximum.value) !== user.value.max_outstanding
  if (action.value === 'adjust')
    return (
      !!pending.value ||
      (adjustmentData.value && adjustmentData.value.delta_mu + user.value.available_mu >= 0)
    )
  return true
})

async function load() {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    const data = await request<UserDetail>(endpoint)
    if (
      data.user?.id !== props.id ||
      data.user.role !== 'customer' ||
      !Array.isArray(data.keys) ||
      !Array.isArray(data.usage)
    )
      throw new Error('用户数据格式异常')
    detail.value = data
  } catch (e) {
    error.value = e instanceof Error ? e.message : '读取用户信息失败'
  } finally {
    loading.value = false
  }
}
onMounted(load)

async function open(next: Action, key?: UserKey) {
  if (!user.value || saving.value || loading.value || error.value) return
  action.value = next
  selected.value = key
  maximum.value = String(user.value.max_outstanding)
  amount.value = reason.value = problem.value = ''
  direction.value = 'credit'
  await nextTick()
  dialog.value?.showModal()
}
function close() {
  if (saving.value) return
  if (pending.value) {
    if (!window.confirm('调账结果尚未确认。关闭后请先核对流水，再发起新的调账。')) return
    pending.value = undefined
    void load()
  }
  dialog.value?.close()
}
const canLeave = () =>
  !saving.value && (!pending.value || window.confirm('调账结果尚未确认，请在再次调账前核对流水。确认离开？'))
onBeforeRouteUpdate(canLeave)
onBeforeRouteLeave(canLeave)

async function apply() {
  if (!user.value || !valid.value || saving.value) return
  saving.value = true
  problem.value = ''
  try {
    if (action.value === 'adjust') {
      if (!pending.value && adjustmentData.value)
        pending.value = { ...adjustmentData.value, request_id: crypto.randomUUID() }
      if (!pending.value) return
      await request<{ user: User }>(endpoint + '/adjust', true, pending.value)
      pending.value = undefined
    } else if (action.value === 'revoke') {
      if (!selected.value) return
      await request(endpoint + '/keys/' + encodeURIComponent(selected.value.id) + '/revoke', true, {})
    } else {
      await request<{ user: User }>(endpoint + '/update', true, {
        enabled: action.value === 'toggle' ? !user.value.enabled : user.value.enabled,
        max_outstanding: action.value === 'limit' ? concurrency(maximum.value) : user.value.max_outstanding,
      })
    }
    dialog.value?.close()
    Message.success('已保存')
    await load()
  } catch (e) {
    if (e instanceof ControlError && [400, 403, 404, 409, 422].includes(e.status)) pending.value = undefined
    problem.value = e instanceof Error ? e.message : '操作失败'
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="stack">
    <div class="page-title">
      <RouterLink :to="{ path: '/users', query: route.query }" class="btn"><ArrowLeft />返回列表</RouterLink>
      <h1>用户详情</h1>
      <button class="btn" :disabled="loading || saving" @click="load">
        <RefreshCw :class="{ spin: loading }" />刷新
      </button>
    </div>
    <div v-if="error" role="alert" class="error-bar">{{ error }}<button @click="load">重试</button></div>
    <div v-else-if="loading && !detail" class="blank" role="status">正在读取用户信息…</div>
    <template v-else-if="detail && user">
      <section class="panel pad stack profile">
        <div class="split">
          <h2>
            {{ user.name
            }}<span :class="['badge', user.enabled ? 'good' : 'bad']">{{
              user.enabled ? '正常' : '已停用'
            }}</span>
          </h2>
          <button
            class="btn"
            :class="{ danger: user.enabled }"
            :disabled="loading || saving"
            @click="open('toggle')"
          >
            {{ user.enabled ? '停用用户' : '启用用户' }}
          </button>
        </div>
        <div class="split">
          <span>{{ user.email }}</span><small>注册于 {{ time(user.created_at) }}</small>
        </div>
        <div class="split">
          <small>租户 ID　{{ user.tenant_id }}</small
          ><small>用户 ID　{{ user.id }}</small>
        </div>
        <div class="metrics">
          <div>
            <small>可用余额</small><strong>{{ money(user.available_mu) }}</strong
            ><button :disabled="loading || saving" @click="open('adjust')"><Wallet />调整余额</button>
          </div>
          <div>
            <small>冻结中</small><strong>{{ money(user.held_mu) }}</strong>
          </div>
          <div>
            <small>累计消费</small><strong>{{ money(user.spent_mu) }}</strong>
          </div>
          <div>
            <small>并发上限</small><strong>{{ user.max_outstanding }}</strong
            ><button :disabled="loading || saving" @click="open('limit')"><Gauge />修改上限</button>
          </div>
        </div>
      </section>
      <section class="panel">
        <div class="section-head">
          <h2><KeyRound />API Key 用量</h2>
          <small>{{ detail.keys.length }} 把未吊销 · 仅显示前缀 · 请求数按 UTC 日统计</small>
        </div>
        <div v-if="!detail.keys.length" class="blank">暂无未吊销的 API Key</div>
        <div v-else class="scroll">
          <table aria-label="API Key 用量">
            <thead>
              <tr>
                <th>名称 / 前缀</th>
                <th>状态</th>
                <th>权限范围</th>
                <th>今日请求 / 每日上限</th>
                <th>总请求</th>
                <th>累计消费 / 上限</th>
                <th>最近使用 / 有效期</th>
                <th>创建时间</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="key in detail.keys" :key="key.id">
                <td>
                  <b>{{ key.name }}</b><small>{{ key.prefix }}…</small>
                </td>
                <td>
                  <span v-if="!user.enabled" class="badge bad">用户已停用</span>
                  <span v-else :class="['badge', keyStatus(key) === '已启用' ? 'good' : 'warn']">{{
                    keyStatus(key)
                  }}</span>
                </td>
                <td class="scopes">
                  {{ key.scopes.map((s) => scopeLabels[s] ?? s).join('、') || '无权限' }}
                </td>
                <td>{{ key.today_requests }} / {{ key.daily_limit || '不限' }}</td>
                <td>{{ key.requests }}</td>
                <td>{{ money(key.spent_mu) }} / {{ key.limit_mu ? money(key.limit_mu) : '不限' }}</td>
                <td>
                  {{ key.last_used_at ? time(key.last_used_at) : '暂未使用'
                  }}<small>{{ key.expires_at ? time(key.expires_at) + ' 到期' : '长期有效' }}</small>
                </td>
                <td>{{ time(key.created_at) }}</td>
                <td>
                  <button class="danger" :disabled="loading || saving" @click="open('revoke', key)">
                    吊销
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
      <section class="panel">
        <div class="section-head">
          <h2><ScrollText />消费与资金流水</h2>
          <small>最近 100 笔 · 人民币</small>
        </div>
        <div v-if="!detail.usage.length" class="blank">暂无资金流水</div>
        <div v-else class="scroll">
          <table aria-label="消费与资金流水">
            <thead>
              <tr>
                <th>时间</th>
                <th>流水号</th>
                <th>类型</th>
                <th>发生金额</th>
                <th>操作后可用</th>
                <th>关联任务 / 原因</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="entry in detail.usage" :key="entry.seq">
                <td>{{ time(entry.created_at) }}</td>
                <td>{{ entry.seq }}</td>
                <td>{{ entryKinds[entry.kind] ?? entry.kind }}</td>
                <td>{{ money(entry.amount_mu) }}</td>
                <td>{{ money(entry.after_available_mu) }}</td>
                <td class="reason">
                  {{ entry.task_id || entry.reason || '—'
                  }}<small v-if="entry.task_id && entry.reason">{{ entry.reason }}</small>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
      <dialog ref="dialog" aria-labelledby="action-name" @cancel.prevent="close">
        <form class="stack" @submit.prevent="apply">
          <div class="split">
            <h2 id="action-name">{{ actions[action] }}</h2>
            <button type="button" aria-label="关闭" :disabled="saving" @click="close"><X /></button>
          </div>
          <small>{{ user.name }} · {{ user.email }}</small>
          <template v-if="action === 'limit'">
            <label
              >并发上限<input
                v-model="maximum"
                type="text"
                inputmode="numeric"
                maxlength="5"
                :disabled="saving"
                required
            /></label>
            <small>同一租户全部 API Key 和网页共用，范围为 1 至 10,000 个在途任务。</small>
          </template>
          <template v-else-if="action === 'adjust'">
            <div class="split">
              <small>当前可用</small><b>{{ money(user.available_mu) }}</b>
            </div>
            <div class="directions">
              <button
                type="button"
                :disabled="saving || !!pending"
                :aria-pressed="direction === 'credit'"
                @click="direction = 'credit'"
              >
                增加余额
              </button>
              <button
                type="button"
                :disabled="saving || !!pending"
                :aria-pressed="direction === 'debit'"
                @click="direction = 'debit'"
              >
                扣减余额
              </button>
            </div>
            <label
              >调整金额（元）<input
                v-model="amount"
                type="text"
                inputmode="decimal"
                placeholder="输入正数，最多 6 位小数"
                :disabled="saving || !!pending"
                required
            /></label>
            <label
              >调账原因<input
                v-model="reason"
                type="text"
                maxlength="200"
                placeholder="必填，写入资金流水"
                :disabled="saving || !!pending"
                required
            /></label>
            <div v-if="adjustmentData" class="split">
              <small>调整后预计可用</small
              ><b :class="{ danger: !valid }">{{ money(user.available_mu + adjustmentData.delta_mu) }}</b>
            </div>
            <small v-if="!valid && adjustmentData" class="danger">扣减金额超过可用余额</small>
            <small v-else-if="!adjustmentData">单笔金额须大于 0 且不超过 100 万元。</small>
            <small v-if="pending && !saving">调账结果尚未确认，重试时将沿用原请求编号。</small>
          </template>
          <template v-else-if="action === 'toggle'">
            <p>
              {{
                user.enabled
                  ? '停用后，该用户将无法登录和使用所属的 API Key。确认停用？'
                  : '确认恢复该用户的访问权限？'
              }}
            </p>
          </template>
          <template v-else-if="action === 'revoke'">
            <p>
              确认吊销 {{ selected?.name }}（{{
                selected?.prefix
              }}…）？使用该密钥的应用将无法继续访问。吊销后无法恢复。
            </p>
          </template>
          <p v-if="problem" role="alert" class="danger">{{ problem }}</p>
          <footer class="row">
            <button type="button" class="btn" :disabled="saving" @click="close">取消</button>
            <button type="submit" class="btn primary" :disabled="saving || !valid">
              {{ confirmText }}
            </button>
          </footer>
        </form>
      </dialog>
    </template>
  </div>
</template>

<style scoped>
.profile,
dialog {
  overflow-wrap: anywhere;
}
.profile h2 {
  flex-wrap: wrap;
  min-width: 0;
}
.metrics {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 18px;
  border-top: 1px solid var(--line);
  padding-top: 18px;
}
.metrics strong {
  display: block;
  font-size: clamp(16px, 2vw, 23px);
  margin: 6px 0;
}
.danger {
  color: var(--red);
}
.scopes,
.reason {
  min-width: 130px;
  max-width: 320px;
  white-space: normal;
  overflow-wrap: anywhere;
}
dialog {
  width: min(430px, 92vw);
  max-height: 92dvh;
  border: none;
  padding: 24px;
  border-radius: 14px;
  color: var(--ink);
}
dialog::backdrop {
  background: #13203860;
}
footer {
  justify-content: flex-end;
}
label {
  display: grid;
  gap: 8px;
}
input {
  min-width: 0;
  width: 100%;
  height: 40px;
  padding: 0 12px;
  border: 1px solid #dbe3f3;
  border-radius: 8px;
}
input:focus {
  outline: 2px solid var(--soft);
  border-color: var(--blue);
}
.directions {
  display: flex;
  background: var(--bg);
  border-radius: 9px;
  padding: 4px;
}
.directions button {
  flex: 1;
  justify-content: center;
  height: 34px;
  color: var(--muted);
  border-radius: 7px;
}
.directions button[aria-pressed='true'] {
  color: var(--blue);
  background: white;
  box-shadow: 0 1px 4px #17243f18;
}
@media (max-width: 780px) {
  .metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
