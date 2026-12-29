"""Render the captured strategy, virtual-time and wall-clock experiments offline."""
import json
import html
from pathlib import Path
from statistics import mean

from multi_report import report, pct

root=Path(__file__).resolve().parents[1]
run=root/'.run'
docs=root/'docs'
sections=[]

def read(key):
    return json.loads((run/key).read_text())

def panel(title,explain,cols,rows,note):
    sections.append((title,explain,cols,rows,note))

def money(mu):
    return f'¥{mu/1000000:.3f}'

def strategy():
    data=[]
    for name,folder in [('成本优先','mc'),('速度优先','ms'),('均衡','mb')]:
        path=run/folder/'metrics'
        d=report(path)
        assert not d['verified']['policy_misses'] and not any(d['audit'].values())
        orders=read(folder+'/metrics/orders.json')
        clean=[o for o in orders if o['status']=='succeeded']
        matched=mean(mean(o['purchase_mu'] for o in clean if o['seconds']==sec) for sec in (5,16))
        d['unit_mu']=d['totals']['purchase_mu']/len(clean)
        d['equal_mix_mu']=matched
        d['queue_p50']=pct([x['sent_s']-x['created_s'] for x in orders],.5)
        (path/'summary.json').write_text(json.dumps(d,ensure_ascii=False,indent=1))
        data.append((name,d))
    panel('三种选路策略 · 360 秒持续补单',
          '每组 8 租户，每租户 16 个并发客户端，4 站各 1 把 Key。各服务双副本，按同一故障脚本并行测试。吞吐只统计前 360 秒交付，等待取受理到首次派单，交付取成功结算。总采购覆盖全批次，等比单价按 5 秒、16 秒订单各占一半重新加权。',
          ['策略','发单期交付','单/分钟','等待 P50 / P95 秒','交付 P95 秒','总采购','单价 / 等比单价','Worker 派单'],
          [[name,d['active']['delivered'],round(d['active']['per_minute'],2),
            f"{d['queue_p50']:.2f} / {d['queue_p95']:.2f}",round(d['p95'],2),
            money(d['totals']['purchase_mu']),f"{money(d['unit_mu'])} / {money(d['equal_mix_mu'])}",
            f"{d['worker_orders']['worker1']} / {d['worker_orders']['worker2']}"] for name,d in data],
          '这组使用两次查单完成的旧模拟时序，四站首次响应另加 1.6、3.6、0.8、2.4 秒。多数派单只有一个站可用。单轮结果接近，不能据此判断某策略在生产环境一定更快。上一轮单独运行且没有这些额外延时，等待 P95 为 106.54 秒，Worker 分配为 543 / 248，仅供参考。')
    panel('故障切换与回执核验',
          '第二站 60 秒拒绝新单。第三站有未完成任务时终止进程，再从持久回执恢复。停机窗口截至开始重启。停机期间已发出的任务保留原站，其余站点继续接新单。',
          ['策略','唯一订单','成功 / 预设失败','停机秒','故障站新单','跨停机恢复','有多站可选','重算候选','抽检下载'],
          [[n,d['totals']['orders'],f"{d['totals']['delivered']} / {d['totals']['failed']}",round(d['hard']['seconds'],1),
            d['soft']['unavailable_sent']+d['hard']['unavailable_sent'],d['verified']['resumed_after_outage'],
            d['multi_candidate'],d['verified']['candidate_checks'],d['verified']['download_checks']] for n,d in data],
          '每个幂等键提交两次。逐单匹配签发许可、模型、站点、报价、资金变动和上游回执。每组注入 8 次受理待确认、4 次查单 429 和 8 笔失败。重复收费、错站、死锁、并发越限、账差和未释放冻结均为零。成本组曾一次在最终预占时命中冷却保护，任务留在队列再调度。')


def comparison():
    for key,depth in [('longrun',24),('longrun-stress',64)]:
        cases=read(key+'.json')['cases']
        rows=[]
        for case in cases:
            for x in case['runs']:
                assert x['reconciled'] and x['peak_account_60s']<=120 and x['peak_key_60s']<=60 and x['peak_key_1s']<=10
                mode={'legacy_1s_5s':'旧版 8 在途','dynamic_fixed_12s':'动态 + 固定 12 秒','dynamic_forecast':'动态 + 分位数'}[x['mode']]
                rows.append([str(case['accounts'])+' / '+str(case['keys']),mode,x['delivered_per_minute'],x['polls_per_task'],
                    x['queue_seconds']['p95'],x['delivery_seconds']['p95'],x['detection_seconds']['p95'],
                    x['peak_active_per_account'],x['queue_at_least_900s_all']])
        panel(f'同批长任务对照 · 每账号 {depth} 笔含排队在途',
              '虚拟时钟以 1 秒推进。每站 600 个任务，使用相同随机种子和真实调度函数。每站两把 Key、两个模型、8 租户，生成需 30～600 秒。旧版首查 1 秒，后续 5 秒。新版按分位数在 10～15 秒内调整。模拟中发现终态即算交付，吞吐含排空，未计网络、数据库或转存时间。平均查单包含失败、429 和停机请求。',
              ['账号 / Key','模式','单/分钟','查单/单','等待 P95 秒','交付 P95 秒','发现 P95 秒','账号峰值在途','排队 ≥900 秒'],rows,
              ('旧版与新版均无超过 15 分钟的排队样本。发现延迟是上游已完成到平台首次查到结果的时间，交付延迟从客户提交起算。'
               if depth==24 else '此组用于观察容量上限。旧版大量任务会越过 15 分钟的排队期限。模拟继续计算到全部排空，不能把超期订单当作真实平台可交付订单。')+
              ' 双 Key 组交付 584/600，客户扣款 ¥2895.500，采购 ¥200.075。八 Key 组交付 2336/2400，客户扣款 ¥12170.500，采购 ¥829.285。各版金额一致，重复请求与回执未重复入账。')


def wall():
    summaries=[]
    for name,source in [('首版自适应','md'),('新版','md2'),('首版自适应','mo'),('新版','mo2')]:
        d=read(f'{source}/metrics/verified.json')
        assert d['deadlocks']==d['drift_mu']==0 and d['keys']==len(d['by_key'])
        summaries.append((name,d))
    panel('真实时钟全链路 · 30～600 秒',
          '这四组经实际 HTTP API、双副本 Worker、Redis、PostgreSQL、RabbitMQ 与 Snap 开发 S3 转存。每站一次性加入 48 笔，时长独立于按秒或按条的采购定价。吞吐包含最后一单的等待，不能代表持续补单时的稳定容量。首版自适应曾允许很长的查单间隔，本次基于生成后发现延迟收紧周期。',
          ['账号 / Key','版本','交付 / 总数','单/分钟','查单/单','等待 P95 秒','交付 P95 秒','发现 P95 秒','采购'],
          [[f"{d['accounts']} / {d['keys']}",n,f"{d['delivered']} / {d['orders']}",d['per_minute'],d['poll_mean'],
            d['wait'][1],d['delivery'][1],d['detection'][1],money(d['purchase_mu'])] for n,d in summaries],
          '四账号新版将完成到发现的 P95 从 29.01 秒缩短到 14.15 秒，但每单查询更多，派单等待 P95 从 77.24 秒增加到 107.81 秒。前两行使用单账号共享池。后两行使用四账号共 6 个资金池，第一、三账号共享，第二、四账号两把 Key 各自独立。每站一笔预设失败、一次 202、一次 429。策略选择不同会改变实际采购总额，核对依据为每笔订单实际选择的 Key 与报价。')
    panel('逐笔对账与限流',
          '复算客户授权金额、客户实扣、采购净支出、资金池分配、模型报价、Worker 决策和回执身份。每个已用租户与 Key 组合抽样回读视频并拒绝跨租户下载。模拟站 429 的 Retry-After 为 2 秒，同 Key 同任务还须满足 5 秒间隔。',
          ['版本','订单','客户实扣','失败释放笔数','资金池','账号峰值在途','429 次数','最短重查秒','回读','差额'],
          [[f"{d['keys']} Key {n}",d['orders'],money(d['charged_mu']),d['failed'],d['pools'],d['peak_scope'],d['limited'],
            d['min_retry_s'],d['downloads'],money(d['drift_mu'])] for n,d in summaries],
          'Redis 另以独立进程验证每秒、每分钟、任务间隔及 120 次账号共享上限。虚拟时钟只用于同样本对照，不能代替这组真实计时与资金验证。')


def events():
    d=read('me2/metrics/verified.json')
    c=read('me2/metrics/http.json')['counts']
    assert c['submit:202']==72 and d['drift_mu']==0 and d['orders']==36
    panel('可选就绪事件与断线降级',
          '本地扩展，一个账号内第一把 Key 订阅 SSE，第二把只轮询。每阶段各 6 单，模拟生成 38 秒。断流时拒绝重连，恢复后再提交一批新任务。事件只唤醒原凭据查单，查单、计费和转存走同一条路径。',
          ['阶段','路径','成功','就绪提示','查单次数','平均查单/单','生成后到交付均值 秒'],
          [[{'online':'正常','disconnected':'断流','reconnected':'恢复'}[x['phase']],
            '事件 + 兜底' if x['alias']=='K-01' else '轮询',x['tasks'],x['hints'],x['polls'],x['mean_polls'],x['mean_after_ready']] for x in d['phases']],
          f"首轮五组同机时 PostgreSQL 连接不足导致 503，沿用租户幂等键重试，36 单均交付。调整实验连接池至每进程最多 6 条后，复测 503 共 {c.get('submit:503',0)} 次。两轮均无重复发单、重复扣费和冻结残留。事件仅在本地模拟站验证，未假定星创提供 SSE。")


def render():
    title='映流 Relay · 多 Key 调度与交付验收'
    top='本机模拟星创，未使用真实付费接口。客户和采购金额为模拟账务。真实时钟测试使用咔嚓 Snap 开发存储，虚拟时钟使用进程内状态。'
    md=['# '+title,'',top,'']
    parts=[]
    for i,(name,desc,cols,rows,note) in enumerate(sections):
        def line(cells):return '| '+' | '.join(map(str,cells))+' |'
        md.extend(['## '+name,'',desc,'',line(cols),line(['---']*len(cols)),*map(line,rows),'',note,''])
        def tr(cells,tag='td'):
            return '<tr>'+''.join(f'<{tag}>{html.escape(str(s))}</{tag}>' for s in cells)+'</tr>'
        body=''.join(tr(r) for r in rows)
        parts.append(f'<section id="p{i}"><small>0{i+1}</small><h2>{name}</h2><p>{desc}</p><div><table><thead>{tr(cols,"th")}</thead><tbody>{body}</tbody></table></div><p class="note">{note}</p></section>')
    nav=''.join(f'<a href="#p{i}">{label}</a>' for i,label in enumerate(['通知降级','长任务','过载','真实交付','账务','策略','切换']))
    css="""*{box-sizing:border-box}body{margin:auto;max-width:1280px;padding:4vw 3vw;background:#10151f;color:#f0f3fb;font:16px/1.75 system-ui,sans-serif}h1{font-size:clamp(25px,3vw,44px);line-height:1.3}p{color:#bfcce2;max-width:1000px}small{float:left;color:#66e6c9;font:600 21px/42px monospace;margin-right:15px}nav{display:flex;gap:18px;flex-wrap:wrap;padding:16px 0}a{color:#8ae7d3;text-decoration:none}section{padding:24px 0;border-top:1px solid #374257;scroll-margin:20px}h2{font-size:23px;margin:0}div{overflow:auto}table{border-collapse:collapse;width:100%;white-space:nowrap;font-size:15px;font-variant-numeric:tabular-nums}td,th{padding:12px;text-align:right;border-bottom:1px solid #334154}td:first-child,th:first-child{text-align:left}th{background:#243148;color:#e3edff}tr:hover{background:#1e3243}td:nth-child(3){color:#70e1c5;font-weight:650}.note{font-size:14px;color:#98b1d2}"""
    (docs/'dispatch-results.md').write_text('\n'.join(md))
    (docs/'dispatch-results.html').write_text(f'<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{title}</title><style>{css}</style><body><h1>{title}</h1><p>{top}</p><nav>{nav}</nav>{"".join(parts)}</body></html>')


if __name__=='__main__':
    if not __debug__:raise RuntimeError('verify without -O')
    events()
    comparison()
    wall()
    strategy()
    render()
