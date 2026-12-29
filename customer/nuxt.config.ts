export default defineNuxtConfig({
  ssr: false,
  compatibilityDate: '2025-07-15',
  devtools: { enabled: false },
  css: ['~/assets/ui.css'],
  app: {
    head: {
      htmlAttrs: { lang: 'zh-CN' },
      title: '映流 Relay · 客户控制台',
      link: [{ rel: 'icon', type: 'image/svg+xml', href: '/relay.svg' }],
    },
  },
})
