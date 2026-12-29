<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronLeft, ChevronRight, RefreshCw, Search, UsersRound } from '@lucide/vue'
import { request } from './control'
import { money, time, type User } from './members'
import UserDetail from './UserDetail.vue'

const router = useRouter()
const route = useRoute()
const id = computed(() => String(route.params.id || ''))
const query = computed(() => String(route.query.q || '').trim())
const page = computed(() => {
  const n = Number(route.query.page)
  return Number.isSafeInteger(n) && n > 0 ? n : 1
})
const current = ref('')
const rows = shallowRef<User[]>([])
const total = ref(0)
const pages = computed(() => Math.max(1, Math.ceil(total.value / 20)))
const loading = ref(false)
const error = ref('')
let revision = 0

function search(q: string, n = 1) {
  return router.push({ path: '/users', query: { q: q.trim() || undefined, page: n > 1 ? n : undefined } })
}
async function load() {
  const version = ++revision
  if (id.value) return
  loading.value = true
  current.value = query.value
  error.value = ''
  try {
    const result = await request<{ data: User[]; total: number }>(
      'users?' + new URLSearchParams({ q: query.value, page: String(page.value) }),
    )
    if (version !== revision) return
    if (!Array.isArray(result.data) || !Number.isInteger(result.total)) throw new Error('用户数据格式异常')
    rows.value = result.data
    total.value = result.total
    if (page.value > pages.value) await search(query.value, pages.value)
  } catch (e) {
    if (version === revision) error.value = e instanceof Error ? e.message : '读取用户列表失败'
  } finally {
    if (version === revision) loading.value = false
  }
}
watch([id, query, page], load, { immediate: true })
onUnmounted(() => revision++)
</script>

<template>
  <UserDetail v-if="id" :key="id" :id="id" />
  <div v-else class="stack">
    <div class="page-title">
      <h1>用户管理</h1>
      <small v-if="!loading && !error">{{ query ? '匹配' : '共' }} {{ total }} 位用户</small>
      <button class="btn" :disabled="loading" @click="load">
        <RefreshCw :class="{ spin: loading }" />刷新
      </button>
    </div>
    <section class="panel">
      <form class="row pad" role="search" @submit.prevent="search(current)">
        <label class="search"
          ><Search /><input
            id="global-search"
            v-model="current"
            aria-label="搜索用户"
            placeholder="搜索用户名称、邮箱或租户 ID"
            maxlength="200"
            type="search"
        /></label>
        <button type="submit" class="btn primary">搜索</button>
        <button v-if="query" type="button" @click="search('')">重置</button>
      </form>
      <div v-if="error" role="alert" class="error-bar">{{ error }}<button @click="load">重试</button></div>
      <div v-else-if="loading" class="blank" role="status">正在读取用户列表…</div>
      <div v-else-if="!rows.length" class="blank">
        <UsersRound />{{ query ? '没有符合条件的用户' : '还没有注册用户' }}
      </div>
      <template v-else>
        <div class="scroll">
          <table aria-label="客户列表">
            <thead>
              <tr>
                <th>用户</th>
                <th>状态</th>
                <th>可用余额</th>
                <th>冻结中</th>
                <th>累计消费</th>
                <th>并发上限</th>
                <th title="含已停用或过期的 Key">未吊销 Key</th>
                <th>注册时间</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="u in rows" :key="u.id">
                <td>
                  <RouterLink :to="{ name: '用户管理', params: { id: u.id }, query: route.query }">{{
                    u.name
                  }}</RouterLink
                  ><small>{{ u.email }}</small>
                </td>
                <td>
                  <span :class="['badge', u.enabled ? 'good' : 'bad']">{{
                    u.enabled ? '正常' : '已停用'
                  }}</span>
                </td>
                <td>
                  <b>{{ money(u.available_mu) }}</b>
                </td>
                <td>{{ money(u.held_mu) }}</td>
                <td>{{ money(u.spent_mu) }}</td>
                <td>{{ u.max_outstanding }}</td>
                <td>{{ u.key_count }}</td>
                <td>{{ time(u.created_at) }}</td>
                <td>
                  <RouterLink :to="{ name: '用户管理', params: { id: u.id }, query: route.query }"
                    >管理<ChevronRight
                  /></RouterLink>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <footer class="split pad">
          <small>共 {{ total }} 位用户 · 每页 20 位</small>
          <div class="row">
            <button aria-label="上一页" class="btn" :disabled="page <= 1" @click="search(query, page - 1)">
              <ChevronLeft />
            </button>
            <span>{{ page }} / {{ pages }}</span>
            <button
              aria-label="下一页"
              class="btn"
              :disabled="page >= pages"
              @click="search(query, page + 1)"
            >
              <ChevronRight />
            </button>
          </div>
        </footer>
      </template>
    </section>
  </div>
</template>

<style scoped>
.search {
  width: min(380px, 100%);
  min-width: 0;
}
.search input {
  min-width: 0;
}
td:first-child :is(a, small) {
  display: block;
  overflow: hidden;
  max-width: 260px;
  text-overflow: ellipsis;
}
footer {
  border-top: 1px solid var(--line);
}
</style>
