import type { Asset } from './domain'
import { customerEndpoint } from './catalog'
// Sessions use the HttpOnly cookie. Tear down all outstanding work before
// a session switch, including delayed requests from a multi-file upload.
export const invalidSession = ref(false)
const lifetime = new AbortController()
export function endRequests() { lifetime.abort() }
export class ApiError extends Error { status = 0; code = '' }
export function issue(err: unknown) {
  return err instanceof ApiError ? err.message : '无法连接到服务，请检查网络后重试。'
}
export async function request<T>(path:string, body?:unknown, key?:string):Promise<T> {
  if (!customerEndpoint(path,body!==undefined)) throw new ApiError('当前操作未开放。')
  const headers = new Headers()
  if (key) headers.set('Idempotency-Key', key)
  if (body !== undefined) headers.set('Content-Type','application/json')
  const response = await fetch(path, {
    headers, method:body===undefined?'GET':'POST',
    body:body===undefined?undefined:JSON.stringify(body??{}),
    credentials:'same-origin', signal:AbortSignal.any([lifetime.signal,AbortSignal.timeout(30000)]), cache:'no-store', redirect:'error',
  })
  const data = await response.json().catch(()=>null)
  lifetime.signal.throwIfAborted()
  if (!response.ok || data == null) {
    if (response.status===401 && !['/v1/auth/login','/v1/auth/register','/v1/auth/reset','/v1/auth/me'].includes(path)) invalidSession.value=true
    const err = new ApiError(data?.error?.message || (response.status===404?'未找到对应记录，请核对编号。':'请求异常，请稍后重试（'+response.status+'）'))
    err.status=response.status
    err.code=data?.error?.code||''
    throw err
  }
  return data
}
export async function list<T>(path:string) {
  return (await request<{data:T[]|null}>(path)).data || []
}
// The customer grant is a signed, tenant-bound, same-origin path. Keep
// signatures intact and never send a reference upload to an arbitrary host.
export function objectURL(url:string) {
  if(!/^\/v1\/files\/[\w-]+\/content\?/.test(url)) throw new ApiError('素材链接无效，请刷新后重试。')
  return url
}
export async function upload(file:File,key:string,progress:(percent:number)=>void) {
  if (!file.size || !/^(image|video|audio)\//.test(file.type)) throw new ApiError('请选择有效的图片、视频或音频。')
  if (file.size>128*1024*1024) throw new ApiError('单个文件不能超过 128 MiB。')
  const grant = await request<{file_id:string;url:string;headers:Record<string,string>;status?:string}>('/v1/files',{
    filename:file.name, content_type:file.type, size_bytes:file.size,
  },key)
  lifetime.signal.throwIfAborted()
  if (grant.status !== 'ready') {
    await new Promise<void>((resolve,reject)=>{
      const xhr = new XMLHttpRequest()
      xhr.open('PUT',objectURL(grant.url))
      xhr.timeout = 600000
      for(const [name,value] of Object.entries(grant.headers||{})) xhr.setRequestHeader(name,value)
      xhr.upload.onprogress = e=>progress(Math.min(99,Math.round(100*e.loaded/file.size)))
      const fail = ()=>reject(new ApiError('文件上传失败，请重试。'))
      xhr.onerror = xhr.ontimeout = xhr.onabort = fail
      // A retry may find that the PUT already succeeded but its reply was lost.
      // Complete is idempotent and also verifies the file belongs to this tenant.
      xhr.onload = ()=> {
        if (xhr.status===409 || xhr.status>=200 && xhr.status<300) resolve()
        else if(xhr.status===401) {invalidSession.value=true;fail()}
        else if(xhr.status===422) reject(new ApiError('素材校验未通过，请检查文件格式和内容。'))
        else fail()
      }
      const stop=()=>xhr.abort()
      lifetime.signal.addEventListener('abort',stop)
      xhr.onloadend=()=>lifetime.signal.removeEventListener('abort',stop)
      xhr.send(file)
    })
  }
  const ready = await request<Asset>('/v1/files/'+encodeURIComponent(grant.file_id)+'/complete',null)
  if (ready.status!=='ready') throw new ApiError('文件尚未通过校验，请稍后重试。')
  progress(100)
  return ready
}
