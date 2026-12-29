<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { ChevronDown, KeyRound, LockKeyhole, Plus, RefreshCw } from '@lucide/vue'
import { authorized, request } from './control'
import {
  accountState,
  catalogOnly,
  catalogSummary,
  credentialError,
  type Account,
  type AccountList,
} from './channelAccounts'
import { clock } from './pokoo'
import { statuses } from './domain'
import type { Source } from './publicStatus'

const props = defineProps<{ refreshId: number }>()
watch(
  () => props.refreshId,
  () => load(),
)
const sources = { starcreate: '星创 AI', pokoo: 'Pokoo' }
const hosts = { starcreate: 'starcreateai.com', pokoo: 'pokoo.wiki' }
const labels = { ...statuses, soldout: '售罄', unknown: '未提供' }
const accounts = shallowRef<Account[]>([])
const ready = ref(false)
const resuming = ref(false)
const readError = ref('')
const writeError = ref('')
const saving = ref(false)
const provider = ref<Source | ''>('')
const name = ref('')
const input = ref<HTMLInputElement>()
const alias = ref<HTMLInputElement>()
const adding = ref(false)
const rotation = ref('')
const removing = ref('')
const editing = computed(
  () => adding.value || rotation.value !== '' || (ready.value && !accounts.value.length),
)
const editor = computed(() => accounts.value.find((a) => a.id === rotation.value))

let revision = 0
let timer: number
let active = true
function schedule() {
  clearTimeout(timer)
  if (!active || document.hidden || !authorized.value) return
  timer = window.setTimeout(load, accounts.value.some((a) => a.syncing) && !readError.value ? 1300 : 30000)
}
function apply(response: AccountList) {
  if (!Array.isArray(response.accounts)) throw new Error('渠道列表格式异常')
  accounts.value = response.accounts
  if (rotation.value && !editor.value) cancel()
  ready.value = true
  resuming.value = false
  readError.value = ''
}
async function load() {
  if (saving.value || !authorized.value) return
  const version = ++revision
  clearTimeout(timer)
  try {
    const response = await request<AccountList>('accounts')
    if (version === revision) apply(response)
  } catch (e) {
    if (version === revision) readError.value = e instanceof Error ? e.message : '无法读取渠道密钥'
  } finally {
    if (version === revision) schedule()
  }
}
function visibilityChanged() {
  clearTimeout(timer)
  if (document.hidden) return
  resuming.value = true
  load()
}
function cancel() {
  adding.value = false
  rotation.value = ''
  removing.value = ''
  provider.value = ''
  name.value = ''
  writeError.value = ''
  if (input.value) input.value.value = ''
}
function selectProvider(id: Source) {
  // The keyed password input is recreated so the previous provider's secret
  // cannot accidentally be submitted to the newly selected provider.
  provider.value = id
  writeError.value = ''
}
async function edit(account?: Account) {
  cancel()
  if (account) {
    provider.value = account.provider
    rotation.value = account.id
  } else adding.value = true
  await nextTick()
  const field = alias.value ?? input.value
  field?.focus()
}
async function write(path: string, body?: object) {
  if (saving.value) return
  saving.value = true
  revision++
  clearTimeout(timer)
  writeError.value = ''
  try {
    const response = await request<AccountList>('accounts' + path, true, body)
    if (!active) return
    apply(response)
    cancel()
  } catch (e) {
    writeError.value = e instanceof Error ? e.message : '操作失败，请刷新核对'
    // A timeout can happen after the server has already rotated or removed a key.
    resuming.value = true
  } finally {
    saving.value = false
    if (active && resuming.value) void load()
    else schedule()
  }
}
function save() {
  if (!input.value || !provider.value || saving.value || resuming.value) return
  const key = input.value.value.trim()
  const label = editor.value?.name ?? name.value.trim()
  writeError.value = credentialError(label, key)
  if (
    !editor.value &&
    accounts.value.some((a) => a.provider === provider.value && a.name.toLowerCase() === label.toLowerCase())
  )
    writeError.value = '该渠道已使用此别名，请换一个别名'
  if (writeError.value) return
  input.value.value = ''
  if (editor.value) void write('/' + editor.value.id + '/rotate', { key })
  else void write('', { provider: provider.value, name: label, key })
}
onMounted(() => {
  load()
  document.addEventListener('visibilitychange', visibilityChanged)
})
onUnmounted(() => {
  active = false
  revision++
  clearTimeout(timer)
  document.removeEventListener('visibilitychange', visibilityChanged)
})
</script>

<template>
  <section class="panel credentials" aria-label="渠道密钥">
    <div class="section-head">
      <h2><KeyRound /> 渠道密钥</h2>
      <small>每 5 分钟自动同步 · 不发起生成</small>
      <button
        v-if="accounts.length && !editing"
        class="btn secondary"
        :disabled="saving || !!readError"
        @click="edit()"
      >
        <Plus /> 添加密钥
      </button>
    </div>
    <div v-if="readError" class="error-bar" role="alert">
      {{ readError }}<button @click="load()">重试</button>
    </div>
    <small v-else-if="!ready || resuming" class="pad" role="status">正在读取渠道配置…</small>
    <form
      v-if="editing && !readError"
      autocomplete="off"
      @submit.prevent="save"
      @keydown.esc="!saving && cancel()"
    >
      <div v-if="editor" class="row">
        更换 {{ sources[editor.provider] }} · {{ editor.name }} 的密钥 <small>{{ editor.mask }}</small>
      </div>
      <div class="fields" :class="{ rotation: editor }">
        <template v-if="!editor">
          <div class="field">
            上游渠道
            <div class="switch" role="group" aria-label="上游渠道">
              <button
                v-for="(label, id) in sources"
                :key="id"
                type="button"
                :aria-pressed="provider === id"
                :disabled="saving"
                @click="selectProvider(id)"
              >
                {{ label }}
              </button>
            </div>
          </div>
          <label class="field"
            >密钥别名
            <input
              ref="alias"
              v-model="name"
              required
              autocomplete="off"
              placeholder="便于区分多个账户"
              :disabled="saving"
            />
          </label>
        </template>
        <label class="field"
          >{{ editor ? '新 API Key' : 'API Key' }}
          <input
            :key="provider + rotation"
            ref="input"
            type="password"
            required
            autocomplete="off"
            spellcheck="false"
            autocapitalize="off"
            :placeholder="provider ? '粘贴 ' + sources[provider] + ' 的密钥' : '请先选择上游渠道'"
            :disabled="saving || !provider"
          />
        </label>
        <div class="row">
          <button v-if="accounts.length" type="button" class="btn" :disabled="saving" @click="cancel">
            取消
          </button>
          <button type="submit" class="btn primary" :disabled="saving || !provider || resuming">
            {{ saving ? '正在保存…' : '保存并同步' }}
          </button>
        </div>
      </div>
      <small class="row">
        <LockKeyhole />
        <span
          >密钥在服务端加密保存，{{
            provider ? '仅向 ' + hosts[provider] + ' 发起只读查询' : '仅用于查询账户和模型信息'
          }}。共享钱包的余额请勿重复累计。</span
        >
      </small>
    </form>
    <div v-if="writeError" class="error-bar" role="alert">{{ writeError }}</div>
    <template v-if="!readError && !resuming">
      <article v-for="a in accounts" :key="a.id">
        <div class="summary">
          <div>
            <b>{{ a.name }}</b>
            <small>{{ sources[a.provider] }} · {{ a.mask }}</small>
          </div>
          <div>
            <small>账户余额</small>
            <b v-if="a.syncing">读取中…</b>
            <template v-else-if="a.balance">
              <b>{{ a.balance.amount }} {{ a.balance.unit }}</b>
              <small v-if="a.balance.cny">¥{{ a.balance.cny }}</small>
            </template>
            <span v-else>未获取</span>
          </div>
          <div>
            <span class="badge" :class="accountState(a).tone">{{ accountState(a).label }}</span>
            <small v-if="a.checkedAt">上次同步 {{ clock(a.checkedAt, true) }}</small>
            <small v-if="a.nextSyncAt">下次同步 {{ clock(a.nextSyncAt, true) }}</small>
          </div>
          <div class="row actions">
            <button :disabled="editing || saving || a.syncing" @click="write('/' + a.id + '/sync')">
              <RefreshCw :class="{ spin: a.syncing }" />同步
            </button>
            <button :disabled="editing || saving" @click="edit(a)">更换密钥</button>
            <button class="bad" :disabled="editing || saving" @click="removing = a.id">移除</button>
          </div>
        </div>
        <div v-if="removing === a.id" class="split confirm">
          确认从 Relay 移除「{{ a.name }}」并停止同步？此操作不会撤销上游密钥。
          <div class="row">
            <button class="btn" :disabled="saving" @click="removing = ''">取消</button>
            <button class="btn bad" :disabled="saving" @click="write('/' + a.id + '/remove')">
              确认移除
            </button>
          </div>
        </div>
        <template v-if="!a.syncing">
          <small v-for="(error, i) in a.errors" :key="'error' + i" class="bad">{{ error }}</small>
          <small v-for="(note, i) in a.warnings" :key="'warn' + i" class="warn">{{ note }}</small>
        </template>
        <details v-if="a.items?.length && !a.syncing">
          <summary>
            {{ catalogSummary(a) }} <span>模型与价格 <ChevronDown /></span>
          </summary>
          <div class="row account-links">
            <RouterLink :to="{ path: '/models', query: { account: a.id } }">查看模型状态</RouterLink>
            <RouterLink :to="{ path: '/catalog', query: { account: a.id } }">查看目录与价格</RouterLink>
          </div>
          <div class="scroll">
            <table>
              <thead>
                <tr>
                  <th>型号 / 上游模型 ID</th>
                  <th>{{ a.catalogSource === 'account' ? '账户可用性' : '公示状态' }}</th>
                  <th>{{ a.catalogSource === 'account' ? '账户报价' : '公示价格' }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in a.items" :key="item.id">
                  <td>
                    <b>{{ item.name }}</b><small>{{ item.id }}</small>
                  </td>
                  <td>
                    <span class="badge" :class="item.status">{{
                      catalogOnly(item) ? '目录可用' : labels[item.status]
                    }}</span>
                    <small v-if="item.note">{{ item.note }}</small>
                  </td>
                  <td>
                    <div v-for="(p, i) in item.prices" :key="i" class="split">
                      <small>{{ p.label || '默认' }}</small> <b>{{ p.amount }} {{ p.unit }}</b>
                    </div>
                    <span v-if="!item.prices?.length">未提供</span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </details>
        <small v-else>{{ catalogSummary(a) }}</small>
      </article>
    </template>
  </section>
</template>

<style scoped>
.account-links {
  gap: 20px;
  margin: 8px 0 16px;
  font-size: 13px;
}
h2 svg {
  color: var(--blue);
  width: 19px;
  height: 19px;
}
form,
article {
  display: grid;
  gap: 12px;
  grid-template-columns: minmax(0, 1fr);
  padding: 18px 24px;
  border-top: 1px solid var(--line);
}
.fields,
.summary {
  display: grid;
  align-items: end;
  grid-template-columns: 174px minmax(130px, 1fr) minmax(180px, 1.5fr) auto;
  gap: 14px;
}
.fields.rotation {
  grid-template-columns: 1fr auto;
}
.field {
  display: grid;
  gap: 7px;
  min-width: 0;
}
input,
.switch {
  width: 100%;
  min-width: 0;
  height: 36px;
  border: 1px solid #dbe3f3;
  border-radius: 8px;
  padding: 0 12px;
}
input:focus {
  outline: 2px solid #7894ff;
  outline-offset: -1px;
}
input::placeholder {
  color: #8595b1;
}
.switch {
  display: flex;
  background: var(--bg);
  border-color: transparent;
  padding: 3px;
}
.switch button {
  flex: 1;
  justify-content: center;
  border-radius: 6px;
  color: var(--muted);
}
.switch button[aria-pressed='true'] {
  color: var(--blue);
  background: white;
  box-shadow: 0 1px 4px #23459824;
  font-weight: 600;
}
.row {
  gap: 8px;
}
.summary {
  align-items: center;
  grid-template-columns: minmax(120px, 1fr) minmax(110px, 1fr) minmax(190px, 1fr) auto;
}
.actions {
  gap: 16px;
  flex-wrap: wrap;
}
.confirm {
  padding: 12px;
  border-radius: 8px;
  background: #fff3df;
}
.error-bar {
  margin: 0 16px 16px;
}
.bad {
  color: var(--red);
}
summary,
summary span {
  display: flex;
  align-items: center;
  gap: 8px;
}
summary {
  cursor: pointer;
  justify-content: space-between;
  color: var(--muted);
  font-size: 13px;
}
summary::-webkit-details-marker {
  display: none;
}
summary span {
  color: var(--blue);
}
details[open] svg {
  transform: rotate(180deg);
}
.scroll {
  max-height: 380px;
  margin-top: 12px;
}
th {
  position: sticky;
  top: 0;
}
td {
  white-space: normal;
  min-width: 130px;
}
td:first-child {
  width: 42%;
  min-width: 200px;
}
td:last-child {
  width: 40%;
  min-width: 220px;
}
.badge.available {
  color: var(--green);
  background: #e4f7f1;
}
.badge.unavailable {
  color: var(--red);
  background: #ffebef;
}
.badge.flaky,
.badge.soldout {
  color: var(--orange);
  background: #fff3df;
}
@media (max-width: 820px) {
  form,
  article {
    padding: 16px;
  }
  .fields,
  .summary {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .fields label:last-of-type,
  .actions {
    grid-column: 1/-1;
  }
  .fields .row {
    grid-column: 1/-1;
    justify-content: flex-end;
  }
}
@media (max-width: 510px) {
  .fields,
  .fields.rotation {
    grid-template-columns: minmax(0, 1fr);
  }
  .summary > div:nth-child(3) {
    grid-column: 1/-1;
  }
  .fields .row .primary {
    flex: 1;
  }
}
</style>
