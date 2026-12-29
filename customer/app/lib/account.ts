export interface User {
  id:string
  name:string
  email:string
  role:'admin'|'customer'
  tenant_id:string
  enabled:boolean
  created_at:string
  max_outstanding:number
  available_mu:number
  held_mu:number
  spent_mu:number
  key_count:number
}

export const scopes = {
  catalog:'模型目录',
  files:'参考素材',
  tasks:'任务管理',
  billing:'余额与账单',
}
export type Scope = keyof typeof scopes

export interface CustomerKey {
  id:string
  name:string
  prefix:string
  scopes:Scope[]
  enabled:boolean
  created_at:string
  expires_at?:string|null
  last_used_at?:string|null
  requests:number
  daily_limit:number
  today_requests:number
  limit_mu:number
  spent_mu:number
}

export interface KeyFields {
  name:string
  scopes:Scope[]
  expires:string
  daily:string
  limit:string
}

export function localExpiry(iso?:string|null){
  if(!iso) return ''
  const date=new Date(iso)
  return new Date(date.getTime()-date.getTimezoneOffset()*60000).toISOString().slice(0,19)
}

export function keyFields(key?:CustomerKey):KeyFields {
  return {
    name:key?.name??'', scopes:key?[...key.scopes]:['catalog'],
    expires:localExpiry(key?.expires_at), daily:String(key?.daily_limit??0),
    limit:String((key?.limit_mu??0)/1e6),
  }
}

// Parse decimal text without rounding, particularly near a zero (unlimited)
// cap. An empty or sub-micro-unit value may not silently disable a limit.
export function keyRequest(value:KeyFields, now=Date.now()) {
  const name=value.name.trim()
  if(!name||Array.from(name).length>60) return {error:'请输入 1～60 个字符的名称。'}
  if(!value.scopes.length) return {error:'请至少选择一项权限。'}
  if(!/^\d+$/.test(value.daily)||Number(value.daily)>10000000) return {error:'每日请求上限应为 0～10000000 的整数。'}
  if(!/^\d+(\.\d{1,6})?$/.test(value.limit)) return {error:'消费上限需为非负金额，最多 6 位小数。'}
  const [units,fraction='']=value.limit.split('.')
  const limit_mu=Number(units)*1e6+Number(fraction.padEnd(6,'0'))
  if(limit_mu>1e12) return {error:'消费上限不能超过 100 万元。'}
  const expiry=value.expires?new Date(value.expires):null
  if(expiry&&!(expiry.getTime()>now)) return {error:'请选择未来的到期时间，留空表示长期有效。'}
  return {body:{name,scopes:[...value.scopes],daily_limit:Number(value.daily),limit_mu,expires_at:expiry?.toISOString()??null}}
}

export function passwordProblem(password:string,confirmation:string){
  const length=Array.from(password).length
  if(length<10||length>128) return '密码长度应为 10～128 个字符。'
  return password===confirmation?'':'两次输入的密码不一致。'
}
