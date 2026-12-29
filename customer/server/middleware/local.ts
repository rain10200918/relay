// Only present in nuxt dev. Static builds are served directly by the Go application.
export default defineEventHandler(event => {
  if (!import.meta.dev) return
  const { pathname, search } = getRequestURL(event)
  if (pathname !== '/healthz' && !pathname.startsWith('/v1/')) return
  const host = getHeader(event, 'host') || ''
  const source = getHeader(event, 'origin')
  if (!/^(127\.0\.0\.1|localhost)(:\d+)?$/.test(host) || source && source !== 'http://' + host)
    throw createError({ statusCode: 403 })
  const origin = 'http://127.0.0.1:8810'
  return proxyRequest(event, origin + pathname + search, {
    headers: { origin },
    streamRequest: true,
    fetchOptions: { redirect: 'manual' },
  })
})
