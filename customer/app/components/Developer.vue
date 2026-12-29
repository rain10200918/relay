<script setup lang="ts">
import { ArrowRight, ArrowUpRight, CircleCheck, Copy, Images, KeyRound, LockKeyhole, SquareTerminal, Terminal } from '@lucide/vue'
import { authFailed, tokenStorage } from '../lib/api'
import { body, copy, go, media, models, page, quote, selectModel, selectedModel } from '../lib/state'
import { mediaLabel, money } from '../lib/domain'
const entered=ref(''), hasKey=!!sessionStorage.getItem(tokenStorage)
const guideSteps=[
  ['准备 API Key','密钥请保存在服务端，避免打包进前端代码。','管理凭证','keys'],
  ['选择模型与规格','用 GET /v1/models 选择平台模型 ID，系统将按规格自动分配渠道。','浏览模型','models'],
  ['提交生成请求','同一笔请求重试时，保留原幂等键和请求参数。','试用生成调试','studio'],
  ['按任务号查询结果','调用 GET /v1/tasks/{id}，成功后读取 outputs。','查看任务记录','tasks'],
] as const
function save(value:string) {
  if(value) sessionStorage.setItem(tokenStorage,value.trim())
  else sessionStorage.removeItem(tokenStorage)
  location.hash='studio'
  location.reload()
}
const base=import.meta.dev?'http://127.0.0.1:8810':location.origin
const path=computed(()=>media.value==='video'?'/v1/videos':'/v1/images/generations')
const example=computed(()=>{
  const submit=!!quote.value
  const args=[ 'curl -X POST '+base+(submit?path.value:'/v1/quotes'),
    '  -H "Authorization: Bearer $RELAY_API_KEY"',
    '  -H "Content-Type: application/json"',
  ]
  if(submit) args.push('  -H "Idempotency-Key: ${RELAY_REQUEST_ID:?请设置请求唯一编号}"')
  const json=JSON.stringify({...body.value,...(submit?{max_charge_mu:quote.value?.authorized_mu}:{})},null,2)
  args.push("  -d '"+json.replaceAll("'","'\\''")+"'")
  return args.join(' '+String.fromCharCode(92)+'\n')
})
const query='curl '+base+'/v1/tasks/"${TASK_ID:?请设置任务号}" '+String.fromCharCode(92)+'\n  -H "Authorization: Bearer $RELAY_API_KEY"'
</script>
<template>
  <section v-if="authFailed||page==='keys'" class="panel stack key">
    <div class="between">
      <div class="row"><span class="tile"><KeyRound/></span><h2>API Key</h2></div>
      <span class="badge" :class="authFailed?'red':'green'">{{authFailed?'需要验证':hasKey?'使用当前标签页密钥':'已通过会话验证'}}</span>
    </div>
    <p class="muted">请输入映流客户 API Key。密钥仅用于当前标签页向同源客户接口发起请求。</p>
    <form class="stack" @submit.prevent="save(entered)">
      <label>客户密钥<input v-model="entered" type="password" placeholder="粘贴 API Key" autocomplete="off" required></label>
      <div class="row">
        <button class="btn primary" :disabled="!entered.trim()"><CircleCheck/>验证并使用</button>
        <button v-if="hasKey" type="button" class="btn" @click="save('')">清除本页密钥</button>
      </div>
    </form>
    <div class="notice">
      <h3 class="row"><LockKeyhole class="blue"/>保护访问凭证</h3>
      使用管理员分配的客户密钥。请勿填写上游渠道密钥，或将密钥放入提示词、客户端源码和公开链接。
    </div>
  </section>
  <section v-else-if="page==='models'" class="panel stack">
    <div class="between"><h2>选用模型</h2><small>平台自动分配渠道，按当前账户套餐计费</small></div>
    <div class="catalog grid">
      <article v-for="(model,i) in models" :key="model.id" class="model">
        <img :src="'/photos/'+[3,1,2,4][i%4]+'.jpg'" alt="">
        <div>
          <div class="between"><h2>{{model.name}}</h2><span :class="['badge',model.available?'green':'']">{{model.available?'可用':'暂停'}}</span></div>
          <small>{{model.id}}</small>
          <h3>{{mediaLabel[model.media]}}生成 · {{model.resolutions.join(' / ')}}</h3>
          <p class="muted">{{model.media==='video'?(model.durations?.length?model.durations.join(' / '):model.min_duration+'–'+model.max_duration)+' 秒 · ':''}}{{model.aspect_ratios.join('、')}}</p>
          <p class="muted">最多 {{model.max_images}} 张图片{{model.max_videos?'、'+model.max_videos+' 段视频':''}}{{model.max_audios?'、'+model.max_audios+' 段音频':''}}{{model.max_references?'，合计最多 '+model.max_references+' 项':''}}</p>
          <h2 class="price">{{money(model.unit_mu)}} / {{model.billing==='per_second'?'秒':model.billing==='per_video'?'条':'张'}}</h2>
          <button class="btn soft fill" :disabled="!model.available" @click="selectModel(model.media,model.id);go('studio')"><ArrowRight/>开始调试</button>
        </div>
      </article>
    </div>
    <div class="notice between">
      <div><h3>通过 API 读取最新模型能力</h3>调用 GET /v1/models 确认可用规格、时长及参考素材限制。</div>
      <a href="#guide" class="btn"><SquareTerminal/>查看接入示例</a>
    </div>
  </section>
  <div v-else class="grid guide">
    <div class="stack">
      <div class="panel steps">
        <h2>发起第一笔{{mediaLabel[media]}}任务</h2>
        <p class="muted">使用服务端密钥，从提交到获取成片。</p>
        <div v-for="([title,desc,action,dest],idx) in guideSteps" :key="dest" class="step">
          <b>{{ idx+1 }}</b><h3>{{title}}</h3>
          <p class="muted small">{{desc}}</p>
          <a :href="'#'+dest" class="link">{{action}}<ArrowRight/></a>
        </div>
      </div>
      <div class="panel stack">
        <h3 class="row"><span class="tile"><Images/></span>需要参考素材？</h3>
        <p class="muted small">POST /v1/files 申请上传，按返回的签名地址 PUT 文件，再 POST /v1/files/{id}/complete。确认就绪后将 file_id 放入 references。</p>
        <a class="link" href="#assets">打开素材库 <ArrowUpRight/></a>
      </div>
    </div>
    <section class="code">
      <div class="between">
        <h3 class="row"><Terminal/> cURL <small>{{selectedModel?.name}}</small></h3>
        <button class="link" @click="copy(example)"><Copy/>复制请求</button>
      </div>
      <pre>{{example}}</pre>
      <div class="tip">
        {{quote?'当前调试参数最高授权 '+money(quote.authorized_mu)+'。金额单位为整数微元。执行上述请求会提交生成任务。':'请先使用 /v1/quotes 获取授权上限。完成生成调试参数后，此处将显示提交请求。'}}
        <br>新任务请设置唯一 RELAY_REQUEST_ID。重试时沿用同一值。
      </div>
      <div class="between">
        <h3>查询生成结果</h3>
        <button class="link" @click="copy(query)"><Copy/>复制查询</button>
      </div>
      <pre>{{query}}</pre>
      <p>任务受理后，将返回的 id 保存为 TASK_ID。每两秒查询一次，任务成功、失败或取消后停止。成功时从 outputs 获取临时下载链接。</p>
    </section>
  </div>
</template>
<style scoped>
.key form{max-width:620px}
.catalog{grid-template-columns:repeat(auto-fit,minmax(min(100%,245px),1fr))}
.model{display:flex;flex-direction:column;min-width:0;border:1px solid var(--line);border-radius:11px;overflow:hidden}
.model img{width:100%;height:168px;object-fit:cover}
.model>div{display:flex;flex:1;flex-direction:column;padding:17px;gap:9px}
.model h3{margin-top:10px}
.model p{font-size:13px}
.model .price{border-top:1px solid var(--line);margin-top:auto;padding:15px 0 5px}
.notice.between{flex-wrap:wrap}
.guide{grid-template-columns:minmax(0,448fr) minmax(0,692fr)}
.steps{padding-bottom:30px}
.steps>p{margin:8px 0 24px}
.step{position:relative;padding:4px 0 24px 48px}
.step:last-child{padding-bottom:0}
.step:not(:last-child):after{content:'';position:absolute;left:15px;top:32px;bottom:2px;width:2px;background:#dee6ff}
.step b{position:absolute;display:grid;place-items:center;top:0;left:0;width:30px;height:30px;border-radius:50%;background:var(--pale);color:var(--blue)}
.step:nth-child(5) b{background:var(--blue);color:white}
.step p{margin:9px 0}
.code{background:#131f35;color:#eef2ff;border-radius:13px;min-width:0;overflow:hidden}
.code .between{padding:20px var(--pad);border-bottom:1px solid #30405a}
.code .between:last-of-type{border-top:1px solid #30405a}
.code p,.code small{color:#afbdd5;font-size:13px}
.code p{padding:0 var(--pad) var(--pad)}
.code .link{color:#79e1cc}
.code pre{font:13px/1.85 ui-monospace,SFMono-Regular,Menlo,monospace;white-space:pre-wrap;overflow-wrap:anywhere;padding:20px var(--pad)}
.tip{margin:0 var(--pad) var(--pad);padding:12px 15px;background:#202f49;border-radius:8px;color:#c4d1e5;font-size:13px;line-height:1.8}
@media(max-width:760px){.guide{grid-template-columns:minmax(0,1fr)}}
</style>
