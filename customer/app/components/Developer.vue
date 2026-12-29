<script setup lang="ts">
import { ArrowRight, Copy, Terminal } from '@lucide/vue'
import { catalogTime, copy, models, selectedModel } from '../lib/state'
import { catalogExample } from '../lib/catalog'
const base=import.meta.dev?'http://127.0.0.1:8810':location.origin
const catalogRequest='curl '+base+'/v1/catalog '+String.fromCharCode(92)+'\n  -H "Authorization: Bearer $RELAY_API_KEY"'
const liveSteps=[
  ['创建 API Key','勾选模型目录权限，复制密钥并存入服务端环境变量 RELAY_API_KEY。','管理密钥','keys'],
  ['获取模型目录','读取统一模型 ID、可选规格、平台售价和最近一次观测状态。','浏览模型','models'],
  ['准备参考素材','素材上传需要勾选参考素材权限。可在工作台用 @ 引用图片、视频或音频。','编辑草稿','studio'],
  ['查询账户记录','任务管理权限可查询 GET /v1/tasks，余额与账单权限可查询 GET /v1/balance 和 GET /v1/usage。','费用明细','billing'],
] as const
</script>
<template>
  <div class="grid guide">
    <div class="panel steps">
      <h2>读取模型目录</h2>
      <p class="muted">通过密钥读取模型信息。付费生成尚未开放。</p>
      <div v-for="([title,desc,action,dest],idx) in liveSteps" :key="dest" class="step">
        <b>{{idx+1}}</b><h3>{{title}}</h3>
        <p class="muted small">{{desc}}</p><a :href="'#'+dest" class="link">{{action}}<ArrowRight/></a>
      </div>
    </div>
    <section class="code">
      <div class="between">
        <h3 class="row"><Terminal/> GET /v1/catalog</h3>
        <button class="link" @click="copy(catalogRequest)"><Copy/>复制请求</button>
      </div>
      <pre>{{catalogRequest}}</pre>
      <p>请在服务端设置 RELAY_API_KEY。返回的 data 为模型列表，warnings 提示目录同步问题。</p>
      <div class="tip">status 表示运行状态，listed 仅表示目录上架。available 表示可选择该模型编辑草稿。<br>
        sale_prices 按分辨率列出平台售价，unit_mu 为整数微元（1 元 = 1,000,000 微元）。
        per_second 按生成秒数乘单价，per_video 按条，per_image 按张。未列出的规格尚未定价，单价为 0 表示免费。
      </div>
      <div class="between">
        <h3>当前模型字段节选</h3><small>{{catalogTime ? models.length+' 个模型' : '暂不可用'}}</small>
      </div>
      <pre v-if="selectedModel">{{ JSON.stringify(catalogExample(selectedModel),null,2) }}</pre>
      <p v-else>当前没有选中的模型。</p>
    </section>
  </div>
</template>
<style scoped>
.guide{grid-template-columns:minmax(0,448fr) minmax(0,692fr)}
.steps{padding-bottom:30px}
.steps>p{margin:8px 0 24px}
.step{position:relative;padding:4px 0 24px 48px}
.step:last-child{padding-bottom:0}
.step:not(:last-child):after{content:'';position:absolute;left:15px;top:32px;bottom:2px;width:1px;background:var(--line)}
.step b{position:absolute;display:grid;place-items:center;top:0;left:0;width:30px;height:30px;border-radius:50%;background:var(--blue-soft);color:var(--blue)}
.step p{margin:9px 0}
.code{background:var(--panel);color:var(--text);border:1px solid var(--line);border-radius:14px;min-width:0;overflow:hidden}
.code .between{padding:20px var(--pad);border-bottom:1px solid var(--line);flex-wrap:wrap}
.code .between:last-of-type{border-top:1px solid var(--line)}
.code p,.code small{color:var(--muted);font-size:13px}
.code p{padding:0 var(--pad) var(--pad)}
.code pre{font:13px/1.85 ui-monospace,SFMono-Regular,Menlo,monospace;white-space:pre-wrap;overflow-wrap:anywhere;padding:16px;background:var(--canvas);border-radius:9px;margin:var(--pad)}
.tip{margin:0 var(--pad) var(--pad);padding:12px 15px;background:var(--pale);border-radius:8px;color:var(--text);font-size:13px;line-height:1.8;overflow-wrap:anywhere}
@media(max-width:760px){.guide{grid-template-columns:minmax(0,1fr)}}
</style>
