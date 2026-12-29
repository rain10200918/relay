import { createApp } from 'vue'
import { createRouter, createWebHashHistory } from 'vue-router'
import '@arco-design/web-vue/es/button/style/css.js'
import '@arco-design/web-vue/es/modal/style/css.js'
import '@arco-design/web-vue/es/input/style/css.js'
import '@arco-design/web-vue/es/message/style/css.js'
import '@arco-design/web-vue/es/pagination/style/css.js'
import '@arco-design/web-vue/es/empty/style/css.js'
import './style.css'
import App from './App.vue'
import OperatorAccess from './OperatorAccess.vue'
import Users from './Users.vue'
import ModelPricing from './ModelPricing.vue'
import ModelStatus from './ModelStatus.vue'
import Channel from './Channel.vue'
import Monitor from './Monitor.vue'
import Simulation from './Simulation.vue'
import Orders from './Orders.vue'

import { lab } from './publicStatus'
import PublicOverview from './PublicOverview.vue'
import PublicModels from './PublicModels.vue'

const routes = [
  { path: '/users/:id?', component: Users, name: '用户管理', meta: { account: true } },
  {
    path: '/security',
    component: OperatorAccess,
    name: '账号安全',
    props: { security: true },
    meta: { account: true },
  },
  { path: '/', component: lab ? Monitor : PublicOverview, name: '运行总览', meta: { publicFeed: !lab } },
  { path: '/monitor', component: Monitor, name: '调度监控' },
  {
    path: '/models/:id?',
    component: lab ? ModelStatus : PublicModels,
    name: '模型状态',
    meta: { publicFeed: !lab },
  },
  {
    path: '/channels',
    component: lab ? Channel : PublicOverview,
    name: '渠道与资源池',
    meta: { publicFeed: !lab },
  },
  lab
    ? { path: '/account', component: Channel, name: '账户与凭据' }
    : { path: '/account', redirect: '/channels' },
  { path: '/pricing', component: ModelPricing, name: '模型定价', meta: { publicFeed: true } },
  { path: '/simulate', component: Simulation, name: '路由模拟' },
  { path: '/quote', component: Simulation, name: '采购价格试算' },
  {
    path: '/catalog',
    component: lab ? Channel : PublicModels,
    name: '上游目录与报价',
    meta: { publicFeed: !lab },
  },
  { path: '/orders/:id?', component: Orders, name: '订单追踪' },
  { path: '/exceptions', component: Orders, name: '异常订单' },
  { path: '/billing', component: Orders, name: '计费与对账' },
  { path: '/ledger', component: Orders, name: '原币采购账单' },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]
const router = createRouter({
  history: createWebHashHistory(),
  routes,
  scrollBehavior: (to, from, saved) =>
    saved ??
    (to.path !== from.path && !(to.name === '模型状态' && from.name === to.name) ? { top: 0 } : false),
})
router.beforeEach((to) => (lab || to.meta.publicFeed || to.meta.account ? true : '/'))
router.afterEach((to) => {
  document.title = String(to.name) + ' · 映流 Relay'
})
const app = createApp(App).use(router)
router.isReady().then(() => app.mount('#app'))
