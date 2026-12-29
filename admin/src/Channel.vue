<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import { Button as AButton, Modal as AModal, Input as AInput } from '@arco-design/web-vue'
import {
  ArrowLeft,
  ArrowUpRight,
  Gauge,
  KeyRound,
  Layers,
  Network,
  Pause,
  Play,
  RefreshCw,
  Wallet,
} from '@lucide/vue'
import { budget, channelTotals, contracts, currency, gates, time, type Overview } from './domain'
import { change, error, writing } from './control'
import Kpis from './Kpis.vue'
import RouteMap from './RouteMap.vue'

const props = defineProps<{ info: Overview }>()
const route = useRoute()
const catalog = computed(() => route.path === '/catalog')
const account = computed(() => route.path === '/account')
const ch = computed(() => props.info.channel)
const totals = computed(() => channelTotals(props.info))
const pokoo = computed(() => props.info.pokoo_channel)
const q = ref('')
const group = ref('')
const rows = computed(() =>
  contracts(props.info).filter(
    (m) =>
      (group.value === '' || group.value === m.gate) &&
      [m.model, m.platform, m.name, m.channel_code, m.supplier].some((s) =>
        s?.toLowerCase().includes(q.value.toLowerCase().trim()),
      ),
  ),
)
const desired = ref<boolean>()
async function toggle() {
  if (desired.value === undefined || desired.value === ch.value.enabled) return
  if (await change('channel', { enabled: desired.value })) desired.value = undefined
}
</script>

<template>
  <div class="stack">
    <div class="page-title">
      <h1>{{ account ? ch.name + ' · ' : '' }}{{ route.name }}</h1>
      <RouterLink to="/models?source=pokoo" class="btn">Pokoo 公开目录 <ArrowUpRight /></RouterLink>
      <RouterLink v-if="catalog" to="/simulate" class="btn primary">模拟选路 <ArrowUpRight /></RouterLink>
      <RouterLink v-if="account || catalog" class="btn" to="/channels"><ArrowLeft /> 返回渠道列表</RouterLink>
      <a-button v-else type="primary" :loading="writing" :disabled="!!error" @click="change('sync')"
        ><RefreshCw /> 校验 {{ ch.code }}</a-button
      >
    </div>
    <template v-if="catalog">
      <section class="panel">
        <div class="section-head">
          <h2>渠道模型映射</h2>
          <small>{{ ch.code }} 上次校验 {{ time(ch.checked_at) }}</small>
          <a-button type="primary" :loading="writing" :disabled="!!error" @click="change('sync')"
            ><RefreshCw /> 校验 {{ ch.code }}</a-button
          >
        </div>
        <div class="tools">
          <a-input allow-clear v-model="q" placeholder="渠道、编码或平台模型" />
          <select v-model="group" aria-label="接入状态">
            <option value="">全部状态</option>
            <option v-for="(v, k) in gates" :key="k" :value="k">{{ v }}</option>
          </select>
          <small>共 {{ rows.length }} 个模型</small>
        </div>
        <div class="scroll">
          <table>
            <thead>
              <tr>
                <th>渠道</th>
                <th>模型 / 编码</th>
                <th>介质</th>
                <th>规格</th>
                <th>原币单价</th>
                <th>平台模型</th>
                <th>接入状态</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="m in rows" :key="m.channel_code + m.model">
                <td>
                  {{ m.supplier }}<small>{{ m.channel_code }}</small>
                </td>
                <td>
                  <b>{{ m.name }}</b><small>{{ m.model }}</small>
                </td>
                <td>{{ m.media === 'video' ? '视频' : '图片' }}</td>
                <td>{{ m.resolution }}</td>
                <td>{{ m.price }} {{ m.points ? '积分' : '豆' }} / {{ m.unit }}</td>
                <td>
                  <RouterLink
                    v-if="m.platform"
                    :to="{
                      path: '/quote',
                      query: { platform: m.platform, model: m.model, channel: m.channel_code },
                    }"
                    >{{ m.platform }}</RouterLink><template v-else>—</template>
                </td>
                <td>
                  <span
                    class="badge"
                    :class="{
                      good: m.gate === 'enabled',
                      bad: m.gate === 'blocked',
                      warn: m.gate === 'review',
                    }"
                    >{{ gates[m.gate] }}</span
                  >
                </td>
                <td>
                  <RouterLink
                    :to="{
                      path: '/models/' + encodeURIComponent(m.model),
                      query: { source: m.points ? 'pokoo' : undefined },
                    }"
                    >详情</RouterLink
                  >
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="blank" v-if="!rows.length">暂无符合条件的模型</div>
      </section>
    </template>
    <template v-else>
      <Kpis
        v-if="!account"
        :items="[
          ['已启用渠道', totals.enabled + ' / ' + totals.count, totals.codes, Network],
          ['账户资源池', totals.count, '按渠道独立管理预算', Layers],
          [
            '已启用渠道剩余上限',
            totals.free,
            '总在途 ' + totals.active + ' / 总上限 ' + totals.capacity,
            Gauge,
          ],
          ['剩余采购预算', currency(totals.available), '采购预占 ' + currency(totals.held), Wallet],
        ]"
      />
      <section class="panel">
        <div class="section-head">
          <h2>{{ account ? ch.name + ' · ' : '' }}账户管理</h2>
          <small>{{ account ? ch.code + ' / 原生异步接口' : '按上游账户汇总 Key 和可用额度' }}</small>
          <RouterLink v-if="!account" to="/catalog" class="btn">目录与价格</RouterLink>
          <RouterLink class="btn secondary" to="/monitor"><Gauge /> 调度监控</RouterLink>
        </div>
        <div class="scroll">
          <table>
            <thead>
              <tr>
                <th>渠道 / 接入范围</th>
                <th>上游账户</th>
                <th>API 凭据</th>
                <th>共享池在途</th>
                <th>剩余预算 / 采购预占</th>
                <th>新单</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              <tr class="selected-row">
                <td>
                  <div class="row">
                    <span class="tile">星</span>
                    <div>
                      <b>{{ ch.name }}</b><small>视频与图片</small>
                    </div>
                  </div>
                </td>
                <td>{{ ch.code }}</td>
                <td>{{ ch.key }}</td>
                <td>
                  {{ ch.active }} / {{ ch.capacity }}<progress :value="ch.active" :max="ch.capacity || 1" />
                </td>
                <td>
                  {{ currency(budget(ch)) }}<small>{{ currency(ch.held_mu) }}</small>
                </td>
                <td>
                  <span class="badge" :class="ch.enabled ? 'good' : 'warn'">{{
                    ch.enabled ? '已启用' : '已暂停'
                  }}</span>
                </td>
                <td>
                  <div class="row">
                    <RouterLink v-if="!account" to="/account">配置</RouterLink>
                    <button
                      :class="ch.enabled ? 'bad' : 'good'"
                      :disabled="writing || !!error"
                      @click="desired = !ch.enabled"
                    >
                      <Pause v-if="ch.enabled" /><Play v-else />{{ ch.enabled ? '暂停新单' : '恢复新单' }}
                    </button>
                  </div>
                </td>
              </tr>
              <tr v-if="pokoo && !account">
                <td>
                  <div class="row">
                    <span class="tile">P</span>
                    <div>
                      <b>{{ pokoo.supplier }}</b><small>视频</small>
                    </div>
                  </div>
                </td>
                <td>{{ pokoo.code }}</td>
                <td>{{ pokoo.alias }}</td>
                <td>
                  {{ pokoo.occupied }} / {{ pokoo.max_active
                  }}<progress :value="pokoo.occupied" :max="pokoo.max_active || 1" />
                </td>
                <td>
                  {{ currency(budget(pokoo)) }}<small>{{ currency(pokoo.held_mu) }}</small>
                </td>
                <td>
                  <span class="badge" :class="pokoo.enabled ? 'good' : 'warn'">{{
                    pokoo.enabled ? '已启用' : '已暂停'
                  }}</span>
                </td>
                <td>
                  <div class="row">
                    <RouterLink to="/models?source=pokoo&approved=1">已接入模型</RouterLink>
                    <RouterLink :to="{ path: '/ledger', query: { channel: pokoo.code } }">核账</RouterLink>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
      <RouteMap v-if="!account" :info="info" />
      <template v-if="account || !pokoo">
        <div class="two wide">
          <section class="panel pad">
            <div class="split">
              <h2><KeyRound /> {{ ch.key }} · {{ ch.code }}</h2>
              <RouterLink v-if="!account" to="/account">账户与凭据 <ArrowUpRight /></RouterLink>
              <RouterLink v-else to="/ledger">核对原币账单 <ArrowUpRight /></RouterLink>
            </div>
            <dl>
              <dt>核准预算</dt>
              <dd>{{ currency(ch.approved_mu) }}</dd>
              <dt>已确认采购</dt>
              <dd>{{ currency(ch.spent_mu) }}</dd>
              <dt>当前预占</dt>
              <dd>{{ currency(ch.held_mu) }}</dd>
              <dt>可用采购预算</dt>
              <dd :class="budget(ch) < 0 ? 'bad' : 'good'">{{ currency(budget(ch)) }}</dd>
            </dl>
            <small>内部采购预算以人民币计。供应商账户余额尚未接入。</small>
          </section>
          <section class="panel pad">
            <div class="split">
              <h2>账户查单窗口</h2>
              <RouterLink to="/monitor">查单监控 <ArrowUpRight /></RouterLink>
            </div>
            <h3>{{ ch.poll_used }} / {{ ch.poll_limit }} <small>次 / 分</small></h3>
            <progress :value="ch.poll_used" :max="ch.poll_limit || 1" />
            <dl>
              <dt>单 Key 上限</dt>
              <dd>{{ ch.key_limit }} 次 / 分</dd>
              <dt>冷却</dt>
              <dd>{{ ch.cooldown_s }} 秒</dd>
            </dl>
          </section>
        </div>
        <section class="panel pad">
          <div class="split">
            <h2>原生协议与权限</h2>
            <RouterLink to="/catalog">目录与价格 <ArrowUpRight /></RouterLink>
          </div>
          <dl>
            <dt>受控出口</dt>
            <dd>创建、按任务号查单、下载</dd>
            <dt>交付存储</dt>
            <dd>{{ ch.bucket }}</dd>
            <dt>上次目录校验</dt>
            <dd>{{ time(ch.checked_at) }}</dd>
          </dl>
        </section>
      </template>
      <a-modal
        :visible="desired !== undefined"
        :title="desired ? '恢复新单' : '暂停新单'"
        :ok-loading="writing"
        :ok-button-props="{ disabled: !!error || desired === ch.enabled }"
        :width="420"
        @cancel="desired = undefined"
        @ok="toggle"
        :mask-closable="false"
      >
        <p>{{ ch.name }} · {{ ch.code }}</p>
        <p>
          {{
            desired === ch.enabled
              ? '渠道状态已变化，请关闭窗口后重试。'
              : desired
                ? '确认重新开放该渠道接收新任务？'
                : '暂停后将停止接收新任务，在途订单继续查单。'
          }}
        </p>
      </a-modal>
    </template>
  </div>
</template>
