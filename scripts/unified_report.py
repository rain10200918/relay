"""Build the standalone compare view from verified, loopback-only metrics."""
import json
from pathlib import Path

root=Path(__file__).resolve().parents[1]
docs=root/'docs'
summary=json.loads((root/'.run/unified-summary.json').read_text())
traces={}
for strategy,folder in [('cost','mf1'),('balanced','mf3'),('speed','mf2')]:
    rows=json.loads((root/'.run'/folder/'metrics/orders.json').read_text())
    # No prompts, task IDs, object URLs, keys, account identifiers or user names.
    s=summary['strategies'][strategy]
    s['busy_slots']={('stc-second-key' if k.startswith('key/') else k):v for k,v in s['busy_slots'].items()}
    traces[strategy]=[[r['model'],r['duration'],r['tenant'],r['status'],
        r['attempts'][0]['site'],r['attempts'][-1]['site'],r['charged_mu'],r['purchase_mu'],
        r['wait_s'],r['delivery_s'],r['attempts'][-1]['closed'],
        r['attempts'][-1]['sent']-r['attempts'][0]['finished'] if len(r['attempts'])>1 else 0] for r in rows]
    assert len(rows)==s['orders']
(docs/'unified-summary.json').write_text(json.dumps(summary,indent=2,ensure_ascii=False)+'\n')
page="""<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>映流 Relay · 双渠道交付实测</title>
<style>
*{box-sizing:border-box}body{margin:0;background:#101219;color:#edf2fc;font:15px/1.7 system-ui,"PingFang SC",sans-serif;font-variant-numeric:tabular-nums}
main{max-width:1160px;margin:auto;padding:46px 25px 80px}header,.row,nav,.numbers{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap}
header{color:#acbddb;border-bottom:1px solid #39415a;padding-bottom:16px}b{color:#fff}h1{font-size:clamp(26px,4vw,42px);letter-spacing:-1px;margin:32px 0 5px}h2{font-size:20px;margin:0 0 12px}p,small,footer{color:#afbbcf}p{margin:5px 0 14px}.numbers{margin:25px 0}.numbers div{flex:1;min-width:130px;border-left:2px solid #4edab9;padding-left:16px;color:#a7b4ca}.numbers b{display:block;font-size:30px;line-height:1.3}
section{border:1px solid #33394e;border-radius:14px;margin:16px 0;padding:22px;background:#191d29}nav{justify-content:flex-start;gap:6px}button,select{background:#22293c;color:#c8d4e8;border:1px solid #38435b;border-radius:7px;padding:8px 12px;font:inherit;font-size:14px;cursor:pointer}button[aria-pressed=true]{background:#e4deff;color:#2b215d}
.scroll{overflow:auto;max-height:425px}table{width:100%;white-space:nowrap;border-collapse:collapse;text-align:right;font-size:14px}td,th{border-bottom:1px solid #30374b;padding:11px 9px}th{position:sticky;top:0;background:#1a1f2e;color:#afbdda;font-weight:500}td:first-child,th:first-child{text-align:left}
svg{width:100%;display:block;min-width:580px}text{fill:#aebbd5;font-size:13px}#legend{display:flex;gap:22px;flex-wrap:wrap}#legend b{font-size:14px}#facts{margin:10px 0 0}footer{padding-top:10px;font-size:13px}.ok{color:#59e2be}.warn{color:#ffcb83}
@media(max-width:660px){main{padding:20px 12px}section{padding:14px}.numbers b{font-size:25px}nav{gap:4px}}
</style><main>
<header><b>映流 RELAY　/　调度实验</b><span>星创 × Pokoo　·　模拟环境</span></header>
<h1>双渠道交付与计费对照</h1>
<p id="lead"></p><div class="numbers" id="numbers"></div>
<section><h2>从提交到交付</h2><div class="scroll"><table id="summary"></table></div>
<p><small>全程吞吐包含队列清空时间。提交期吞吐只计开始后 72 秒内已完成转存的订单。平均等待为建单至首次派发，交付延迟为建单至交付终态，两项仅统计成功订单。</small></p>
<div class="row"><div id="legend"></div><nav id="charts"><button data-kind="done" aria-pressed="true">累计交付</button><button data-kind="waiting">等待首次派发</button><button data-kind="latency">交付延迟分布</button></nav></div>
<div class="scroll"><svg viewBox="0 0 1020 252" id="plot" role="img" aria-label="三种策略对照曲线"></svg></div>
</section>
<section><h2>跨渠道改派</h2><div class="scroll"><table id="switches"></table></div><p id="facts"></p></section>
<section><div class="row"><h2>逐单核账</h2><nav><select id="mode" aria-label="策略"></select><select id="subset" aria-label="订单类型"><option value="all">全部订单</option><option value="reroute">成功改派</option><option value="fail">预设失败</option><option value="single">仅星创可接的 16 秒订单</option></select></nav></div>
<p id="bill"></p><div class="scroll"><table id="orders"></table></div></section>
<footer id="notes"></footer></main>
<script>
const d=DATA_HERE, T=TRACE_HERE, s=d.strategies, t=d.totals, E=d.experiment, ids=['cost','balanced','speed'], colors=['#5edef4','#bf9cff','#59e2a9'], labels=['成本优先','均衡','速度优先']
const $=id=>document.getElementById(id), num=(v,n=2)=>v.toFixed(n), cash=(mu,n=2)=>'¥'+num(mu/1e6,n), site=k=>k==='STC-01'?'星创':'Pokoo', sum=a=>a.reduce((b,x)=>b+x,0)
const tbl=(id,cols,rows)=>$(id).innerHTML='<thead><tr>'+cols.map(x=>'<th>'+x+'</th>').join('')+'</tr></thead><tbody>'+rows.map(r=>'<tr>'+r.map(x=>'<td>'+x+'</td>').join('')+'</tr>').join('')+'</tbody>'
const names=ids.map((k,i)=>'<b style="color:'+colors[i]+'">●　'+labels[i]+'</b>')
$('lead').textContent='8 租户 · 4 个服务各双副本 · 星创 2 把 Key / Pokoo 1 把 Key · 每组首波并发 64 次提交，之后每 6 秒追加 8 笔双发订单。'
$('numbers').innerHTML=[['有效订单',t.orders],['成功交付',t.delivered],['单站拒绝后交付',sum(Object.values(t.switched))],['资金差异',cash(t.drift_mu)],['重复扣费',t.duplicate_captures]].map(r=>'<div>'+r[0]+'<b>'+r[1]+'</b></div>').join('')
$('legend').innerHTML=names.join('')
tbl('summary',['策略','全程 条/分','提交期 条/分','平均等待','平均交付','交付 P95','模拟采购','每条采购'],ids.map((k,i)=>{const r=s[k];return[names[i],num(r.delivered_per_minute),num(r.window_per_minute),num(r.wait_s.mean)+' s',num(r.delivery_s.mean)+' s',num(r.delivery_s.p95)+' s',cash(r.purchase_mu,4),cash(r.per_delivery_mu,3)]}))
function plot(kind){
 const latency=kind==='latency',peak=Math.max(...ids.map(k=>s[k].seconds)),w=latency?100:Math.ceil(peak/20)*20
 const values=ids.map(k=>Array.from({length:w+1},(_,i)=>{
 const rows=T[k].filter(x=>x[3]==='succeeded')
 if(latency)return rows[Math.max(0,Math.ceil(i*rows.length/100)-1)]&&rows.map(x=>x[9]).sort((a,b)=>a-b)[Math.max(0,Math.ceil(i*rows.length/100)-1)]
 if(kind==='done')return rows.filter(x=>x[10]<=i).length
 return T[k].filter(x=>x[10]-x[9]<=i&&x[10]-x[9]+x[8]>i).length
 }))
 const max=Math.max(4,4*Math.ceil(Math.max(...values.flat())/4)),xx=i=>53+920*i/w, yy=y=>212-180*y/max
 let svg=''
 for(let i=0;i<=4;i++)svg+='<path d="M53 '+yy(i*max/4)+'h920" stroke="#353d53"/><text x="42" y="'+(yy(i*max/4)+4)+'" text-anchor="end">'+i*max/4+(latency?'s':'')+'</text>'
 for(let i=0;i<=w;i+=20)svg+='<text text-anchor="middle" x="'+xx(i)+'" y="237">'+(latency?'P'+i:i+'s')+'</text>'
 if(!latency)svg+='<path d="M'+xx(72)+' 28v184" stroke="#939db5" stroke-dasharray="5 5"/><text x="'+(xx(72)-44)+'" y="18">停止注入 · 72s</text>'
 values.forEach((v,j)=>svg+='<polyline stroke-linejoin="round" stroke="'+colors[j]+'" stroke-width="2.5" fill="none" points="'+v.map((n,i)=>xx(i)+','+yy(n)).join(' ')+'"/>')
 $('plot').innerHTML=svg
}
$('charts').onclick=e=>{if(!e.target.dataset.kind)return;for(const b of $('charts').children)b.setAttribute('aria-pressed',b===e.target);plot(e.target.dataset.kind)}
plot('done')
tbl('switches',['策略','星创 → Pokoo','Pokoo → 星创','平均再派','最长再派','交付 星创 / Pokoo','可双选 / 派发','查单 / 受理'],ids.map((k,i)=>{const r=s[k];return[names[i],r.switched['STC-01->POK-02']||0,r.switched['POK-02->STC-01']||0,num(r.switch_delay_s.mean)+' s',num(r.switch_delay_s.max)+' s',r.delivered_by_site['STC-01']+' / '+r.delivered_by_site['POK-02'],r.candidates.two_providers+' / '+sum(Object.values(r.sent)),r.polls_per_accepted]}))
$('facts').textContent='单站明确拒绝且有可用备选时，先确认零采购，再排队改派。两站都拒绝的 6 笔与受理后失败的 12 笔均已解冻。合计释放 '+cash(t.released_mu)+'，保留 '+(t.open_cases.poll_refunded||0)+' 笔退款复核。'
$('mode').innerHTML=ids.map((k,i)=>'<option value="'+k+'">'+labels[i]+'</option>').join('')
function ledger(){
 const k=$('mode').value,f=$('subset').value
 const a=T[k].filter(x=>f==='all'||f==='reroute'&&x[4]!==x[5]&&x[3]==='succeeded'||f==='fail'&&x[3]==='failed'||f==='single'&&x[0]==='seedance-2.5'&&x[1]===16)
 $('bill').textContent=a.length+' 笔　·　客户实扣 '+cash(sum(a.map(x=>x[6])))+'　·　采购 '+cash(sum(a.map(x=>x[7])),4)
 tbl('orders',['租户','模型','时长','渠道路径','状态','再派等待','终态耗时','客户实扣','采购净额'],a.map(x=>[x[2],x[0],x[1]+' s',site(x[4])+(x[4]!==x[5]?' → '+site(x[5]):''),x[3]==='succeeded'?'<span class="ok">交付</span>':'<span class="warn">已解冻</span>',x[11]>0?num(x[11])+' s':'—',num(x[9])+' s',cash(x[6]),cash(x[7],4)]))
}
$('mode').onchange=$('subset').onchange=ledger;ledger()
$('notes').textContent='实验边界　'+s.cost.start.slice(0,10)+'　同一台机器并行对照，部分时段有构建负载。各组 Redis 超时日志行数按上表顺序为 '+ids.map(k=>sum(Object.values(s[k].worker_redis_timeout_lines))).join(' / ')+'。星创模拟 30 秒生成，Pokoo 常规任务首次查单即完成。产物使用同一段 5 秒 MP4，实际转存到 Snap 开发 S3。模拟价格、延迟和吞吐仅用于本次回归。'
</script></html>"""
payload=lambda v:json.dumps(v,ensure_ascii=False,separators=(',',':')).replace('<','\\u003c')
(docs/'unified.html').write_text(page.replace('DATA_HERE',payload(summary)).replace('TRACE_HERE',payload(traces)))

