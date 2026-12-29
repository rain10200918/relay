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
import ModelStatus from './ModelStatus.vue'
import Channel from './Channel.vue'
import Monitor from './Monitor.vue'
import Simulation from './Simulation.vue'
import Orders from './Orders.vue'

const routes = [
  { path: '/', component: Monitor, name: '运行总览' },
  { path: '/monitor', component: Monitor, name: '调度监控' },
  { path: '/models/:id?', component: ModelStatus, name: '模型状态' },
  { path: '/channels', component: Channel, name: '渠道与资源池' },
  { path: '/account', component: Channel, name: '账户与凭据' },
  { path: '/simulate', component: Simulation, name: '路由模拟' },
  { path: '/quote', component: Simulation, name: '采购价格试算' },
  { path: '/catalog', component: Channel, name: '目录与价格' },
  { path: '/orders/:id?', component: Orders, name: '订单追踪' },
  { path: '/exceptions', component: Orders, name: '异常订单' },
  { path: '/billing', component: Orders, name: '计费与对账' },
  { path: '/ledger', component: Orders, name: '原币采购账单' },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]
const router = createRouter({
  history: createWebHashHistory(),
  routes,
  scrollBehavior: (to, from, saved) => saved ?? (to.path !== from.path ? { top: 0 } : false),
})
router.afterEach((to) => {
  document.title = String(to.name) + ' · 映流 Relay'
})
createApp(App).use(router).mount('#app')
