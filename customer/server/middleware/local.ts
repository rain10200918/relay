// Only present in nuxt dev. Static builds are served directly by the Go application.
export default defineEventHandler(event => {
  if (!import.meta.dev) return
  const { pathname, search } = getRequestURL(event)
  const session = pathname === '/__relay/session' && event.method === 'GET'
  if (!session && pathname !== '/healthz' && !/^\/(v1|objects)\//.test(pathname)) return
  const host = getHeader(event, 'host') || ''
  const source = getHeader(event, 'origin')
  if (!/^(127\.0\.0\.1|localhost)(:\d+)?$/.test(host) || source && source !== 'http://' + host)
    throw createError({ statusCode: 403 })
  const origin = 'http://127.0.0.1:8810'
  return proxyRequest(event, origin + (session ? '/' : pathname + search), {
    headers: { origin },
    streamRequest: true,
    fetchOptions: { redirect: 'manual' },
  })
})
