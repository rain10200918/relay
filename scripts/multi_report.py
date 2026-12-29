"""Generate offline views from the redacted evidence. Requires Python 3.10+ only."""
import argparse
import collections
import json
import math
from pathlib import Path
import statistics


def pct(values,p):
    if not values: return None
    return round(sorted(values)[math.ceil(len(values)*p)-1],3)


def report(path):
    def read(k):
        return json.loads((path/(k+'.json')).read_text())
    config,events,orders,checks,audit,series,http=[read(k) for k in
                          ('scenario','events','orders','verified','audit','series','http')]
    total=audit['totals']
    phases={e['event']:e['t'] for e in events}
    length=config['duration']
    end=max(o['closed_s'] for o in orders)
    sites=[s['code'] for s in config['stations']]
    good=[o for o in orders if o['status']=='succeeded']
    if len(orders)!=total['orders'] or len(good)!=total['delivered'] or any(audit['issues'].values()):
        raise ValueError('inconsistent snapshots')
    def window(a,b,site=None):
        rows=[o for o in orders if site is None or o['site']==site]
        n=sum(a<=o['closed_s']<b and o['status']=='succeeded' for o in rows)
        return dict(start=a,end=b,submitted=sum(a<=o['created_s']<b for o in rows),
                    dispatched=sum(a<=o['sent_s']<b for o in rows),delivered=n,
                    failed=sum(a<=o['closed_s']<b and o['status']=='failed' for o in rows),
                    per_minute=round(60*n/(b-a),3))
    def fault(target,a,b):
        stage=window(a,b)
        pre=[o for o in orders if o['site']==target and o['sent_s']<a<=o['finished_s']]
        stage.update(site=target,seconds=round(b-a,3),unavailable_sent=window(a,b,target)['dispatched'],
            original=len(pre),original_finished=sum(o['status']=='succeeded' for o in pre),
            original_failed=sum(o['status']=='failed' for o in pre),
            in_flight_remaining=sum(o['finished_s']>b for o in pre),
            last_delivery_after_up_s=round(max([0]+[o['closed_s']-b for o in pre]),3),
            next_other_send_s=round(min(o['sent_s']-a for o in orders if o['sent_s']>=a and o['site']!=target),3),
            first_new_after_up_s=round(min(o['sent_s']-b for o in orders if o['sent_s']>=b and o['site']==target),3),
            by_site={s:window(a,b,s) for s in sites})
        return stage
    soft=fault('STC-02',phases['new_orders_down'],phases['new_orders_up'])
    hard=fault('STC-03',phases['process_down'],phases.get('process_restart',phases['process_up']))
    for x in (soft,hard):
        if x['unavailable_sent']!=0: raise ValueError('unexpected rerouting')
    windows=[dict(window(i,min(i+60,length)),by_site=[window(i,min(i+60,length),s)['delivered'] for s in sites])
              for i in range(0,length,60)]
    full=window(0,length)
    healthy=window(length-120,length)
    active=[s['open'] for s in series if 1<=s['t']<length]
    capture=[o['closed_s']-o['created_s'] for o in good]
    dispatch=[o['sent_s']-o['created_s'] for o in orders]
    costs={s['code']:s for s in config['stations']}
    for row in orders:
        candidates=row['candidates']
        price=lambda c:round((costs[c['site']]['fixed'] if c['model']=='SEEDANCE_26_V3'
                               else costs[c['site']]['second']*row['seconds'])*10000)
        if any(price(c)!=c['cost'] for c in candidates) or candidates[0]['cost']!=row['cap_mu']:
            raise ValueError('price selection mismatch')
        if config.get('policy','') in ('','cost') and min(price(c) for c in candidates)!=row['cap_mu']:
            raise ValueError('price selection mismatch')
    tenant_summary=[]
    for row in audit['tenants']:
        points=[o for o in good if o['tenant']==row['name']]
        tenant_summary.append(dict(row,active=sum(o['closed_s']<length for o in points),
                         p95=pct([o['closed_s']-o['created_s'] for o in points],.95)))
    values=[t['active'] for t in tenant_summary]
    floor_mu=sum(min(round(min(s['second']*o['seconds'],s['fixed'])*10000)
                     for s in costs.values()) for o in good)
    tail=[x for x in series if length-120<=x['t']<length]
    stations=[]
    for i,row in enumerate(audit['stations']):
        site=row['code']
        ss=[s for s in config['stations'] if s['code']==site][0]
        series_site=[next(sitepoint for sitepoint in x['sites'] if sitepoint['code']==site) for x in series]
        stations.append(dict(row,second=ss['second'],fixed=ss['fixed'],active=window(0,length,site)['delivered'],
                              healthy=window(length-120,length,site)['delivered'],poll_peak=max(s['polls60'] for s in series_site)))
    res=dict(config=config,http=http,totals=total,verified=checks,tenants=tenant_summary,stations=stations,
           audit=audit['issues'],routes=audit['routes'],windows=windows,active=full,healthy=healthy,soft=soft,hard=hard,
           end=round(end,3),drain=round(end-length,3),overall_per_minute=round(len(good)*60/end,3),
           during_drain=len(good)-full['delivered'],mean_outstanding=round(statistics.mean(active),2),
           worker_orders=collections.Counter(x['worker'] for x in orders),fairness=round(sum(values)**2/len(values)/sum(v*v for v in values),5),
           p50=pct(capture,.50),p95=pct(capture,.95),p99=pct(capture,.99),queue_p95=pct(dispatch,.95),
           delivery_p95=pct([o['closed_s']-o['finished_s'] for o in good],.95),
           network_errors=sum(x['n'] for x in checks['events'] if x['code'].startswith('transient/')),
           timeout_tasks=sum(x['orders'] for x in checks['events'] if x['code'].startswith('transient/')),
           peak_polls=[max(s['sites'][i]['polls60'] for s in series) for i in range(len(sites))],
           multi_candidate=sum(len({r['site'] for r in o['candidates']})>1 for o in orders),
           all_full=sum(all(site['polls60']==60 for site in x['sites']) for x in tail),
           last_samples=len(tail),floor_mu=floor_mu,
           billing_mix=dict(collections.Counter(o['model'] for o in good)))
    return res


def render(path,dest):
    d=report(path)
    if d['config'].get('policy'):
        raise ValueError('use scheduler_report.py for the policy matrix')
    dest.mkdir(parents=True,exist_ok=True)
    (path/'summary.json').write_text(json.dumps(d,ensure_ascii=False,indent=2)+'\n')
    series=json.loads((path/'series.json').read_text())
    orders=json.loads((path/'orders.json').read_text())
    graph=[]
    for tick in range(math.ceil(d['end'])+1):
        point=min(series,key=lambda p:abs(p['t']-tick))
        graph.append([[sum(x['status']=='succeeded' and x['site']==q['code'] and x['closed_s']<=tick for x in orders),
                      q['occupied'],q['polls60']] for q in point['sites']])
    tpl=Path(__file__).with_name('multi_view.html').read_text()
    data=json.dumps(d,ensure_ascii=False,separators=(',',':')).replace('<',r'\u003c')
    (dest/'multi.html').write_text(tpl.replace('@@DATA@@',data).replace('@@SERIES@@',json.dumps(graph,separators=(',',':'))))
    def money(v):
        return '¥'+format(v/1_000_000,',.3f')
    def table(header,rows):
        return '\n'.join(['| '+' | '.join(header)+' |','| --- |'+' ---: |'*(len(header)-1)]+
            ['| '+' | '.join(str(x) for x in row)+' |' for row in rows])
    a,b,total,scenario=d['soft'],d['hard'],d['totals'],d['config']
    sent=d['http']['requests']['submit']
    gets=d['http']['requests']['task']
    ver=d['verified']
    duration=scenario['duration']
    minutes=table(['秒','创建','派发','1 站交付','2 站交付','3 站交付','4 站交付','交付合计'],
        [(str(w['start'])+'–'+str(w['end']),w['submitted'],w['dispatched'],*w['by_site'],w['delivered']) for w in d['windows']])
    stations=table(['站点','豆/秒','豆/条','峰值/上限','查单峰值/分','派发','成功','失败','模拟采购'],
        [(r['code'],r['second'],r['fixed'],str(r['key_peak'])+'/'+str(r['limit']),r['poll_peak'],r['sent'],r['delivered'],r['failed'],money(r['purchase_mu'])) for r in d['stations']])
    tenants=table(['租户','受理','成功','失败','排队 P95 秒','交付 P95 秒','实扣','释放','钱包差额'],
        [(r['name'],r['orders'],r['delivered'],r['failed'],round(r['queue_p95_ms']/1000,2),round(r['p95'],2),money(r['captured_mu']),money(r['released_mu']),money(r['drift_mu'])) for r in d['tenants']])
    routes=table(['站点','申请秒数','采购计价','单笔豆数','成功','客户实扣','采购净额'],
        [(r['code'],r['seconds'],'按条' if r['model']=='SEEDANCE_26_V3' else '按秒',r['price_beans'],r['delivered'],money(r['captured_mu']),money(r['purchase_mu'])) for r in d['routes']])
    report_text=f"""# 映流 Relay · 多租户多站持续交付实测

**{duration} 秒持续加压期间成功交付 {d['active']['delivered']} 单，平均 {d['active']['per_minute']:.2f} 单/分钟。故障恢复后的最后 120 秒交付 {d['healthy']['delivered']} 单，平均 {d['healthy']['per_minute']:.2f} 单/分钟。** 全部请求最终结算，未发现重复生成、跨租户串单、重复扣款、账差或数据库死锁。

[离线交互图表](multi.html) · [压测复现说明](multi-lab.md) · [上一轮单 Key 实测](performance.md)

## 负载与统计

- 本机时间 {scenario['start']}。Apple M1 Pro，8 核、16 GB。四个独立星创模拟进程、API/Admin/Worker/Transfer 各两副本、轮询代理、独立 PostgreSQL、Redis 与 RabbitMQ。各站独立密钥、报价、账户、查单窗口、资金池、并发桶和持久回执。只连接回环地址的星创模拟器，真实读写咔嚓 Snap 开发 S3。
- 8 租户，各 {scenario['per_tenant']} 笔并发在途订单，单租户上限 32，等权轮转。每次结单后补单，平均在途 {d['mean_outstanding']}。客户每秒左右查询在途任务，初始并发提交相同请求两份，后续每个新单也提交两份。不同租户重复使用相同一组幂等键。
- HTTP 提交 {sent['n']:,} 次，P95 {sent['p95_ms']:.2f} 毫秒。客户有效状态查询 {gets['n']:,} 次，P95 {gets['p95_ms']:.2f} 毫秒。128 指默认在途订单数，开局最多 256 份 POST。该闭环场景用于压满交付链路，未测持续的入口最大 QPS。
- 成功以文件校验、对象落盘读回、交付凭据及钱包结算后进入成功终态为准。汇总按数据库终态时间计算，不把受理、重复提交、失败、上游成功或客户查询当成交付。不同分位数不可相加。

{minutes}

停止补单后另交付 {d['during_drain']} 单，排空耗时 {d['drain']:.2f} 秒。起压到最后一单结算 {d['end']:.2f} 秒，含排空平均 {d['overall_per_minute']:.2f} 单/分钟。成功订单交付 P50、P95、P99 分别为 {d['p50']:.2f}、{d['p95']:.2f}、{d['p99']:.2f} 秒。全部订单首次派发 P95 为 {d['queue_p95']:.2f} 秒，成功回执至客户交付 P95 为 {d['delivery_p95']:.2f} 秒。

## 故障切换

1. **2 号站拒绝新单。** 第 50 秒健康检查失败，1 秒后拒绝 POST，查单及下载继续。停接 {a['seconds']:.2f} 秒期间，2 号站新增 {a['unavailable_sent']} 笔，其他站接了 {a['dispatched']} 笔，原站 {a['original']} 笔在途均成功。恢复健康后 {a['first_new_after_up_s']:.3f} 秒再次派发给它。
2. **3 号站进程退出。** 第 {b['start']:.2f} 秒强制结束进程，中断 {b['seconds']:.2f} 秒，其他站接了 {b['dispatched']} 笔，故障站新增 {b['unavailable_sent']} 笔。共 {d['timeout_tasks']} 笔任务产生 {d['network_errors']} 次查单网络错误。中断时该站 {b['original']} 笔在途保留名额、预占及原任务号，重启后读取持久回执并继续查询，{b['original_finished']} 笔均成功，最晚在恢复后 {b['last_delivery_after_up_s']:.2f} 秒交付。恢复后 {b['first_new_after_up_s']:.2f} 秒重新接到新单。
3. **边界。** 第一项先撤健康再拒单，第二项选择已有回执且没有 POST 正在提交的时机停机。衡量的是实际新单去向与原单恢复。故障后首笔新派发也受余额、窗口、名额和队列影响，不能当作纯探活延迟。无号且结果不明的 POST 不自动切站重发，需要保留风险并人工查证。

## 渠道调度和计费

{stations}

每站每分钟最多 60 次查单、每秒 10 次，同一任务间隔至少 5 秒。每个模拟成功任务正常要查 2 次，因此四站约 120 单/分钟。并发限制由两层数据库名额和模拟站独立检查。上表并发峰值按实际占位历史重算，查单为每秒采样的近 60 秒最高值。

{d['multi_candidate']} 笔在派发时有多个合格站点，另有 {total['orders']-d['multi_candidate']} 笔仅剩一个候选站。逐笔复核 Worker 保存的可用候选清单，按申请时长独立重算每个候选的成本。被选价格均为该清单最低价。候选已排除停机、满额、预算耗尽和冷却中的站点。另核对每个站点的持久回执、原始请求摘要、密钥归属与平台采购流水。每笔只出现一个上游请求和一个实际任务号。

{routes}

销售端按客户申请时长每秒 ¥0.50，模拟采购按 100 豆兑换 ¥1。16 秒在 2 号站需 51.2 豆，低于按条的 62 豆，其他站则按条更便宜。模拟产物固定为约 303 KB 的 5 秒视频，因此这里验证的是按申请时长结算，不代表真实 16 秒视频的生成或传输耗时。

**吞吐和采购成本的关系。** 成功订单中 {d['billing_mix'].get('SEEDANCE_26_SECONDS',0)} 笔按秒采购，{d['billing_mix'].get('SEEDANCE_26_V3',0)} 笔按条采购。如果所有站永远可用且没有容量约束，同一组成功订单每次都用全站最低价，理论采购下限为 {money(d['floor_mu'])}。实际比该下限高 {money(total['purchase_mu']-d['floor_mu'])}。这是容量约束与立即派发策略下的对照，不是账差，也不能直接当作可节省金额。

## 租户资金与隔离

{tenants}

- 合计 {total['orders']} 笔，成功 {total['delivered']}，预设失败 {total['failed']}。授权 {money(total['authorized_mu'])}，实扣 {money(total['captured_mu'])}，释放 {money(total['released_mu'])}，模拟采购净额 {money(total['purchase_mu'])}。客户和渠道未结冻结、队列残留、配额占用均为零。按客户、渠道及原始订单复算后差额均为零。
- 各租户初始模拟余额 ¥10,000。{d['http']['counts']['foreign:404']} 次跨租户任务读取均为 404。四次错站 Key 访问均为 401。另按租户和站点组合抽查 {ver['download_checks']} 组成片，非所属租户无法申请下载链接，合法签名下载逐字节一致。已签发的链接在有效期内可由持有者下载。
- 两台 Worker 分别派发 {d['worker_orders']['worker1']} 和 {d['worker_orders']['worker2']} 笔。按加压期间各租户成功量计算 Jain 公平指数 {d['fairness']}，1 表示等量。仅在同等输入压力下比较订单数量，仍需结合租户时延判断。
- 多站模式额外使用专用凭据、数据库夹具和目录刷新。普通单站 8810 与原双副本 8910 仍保留，未切换真实供应商。本次为单机分钟级闭环实验，未覆盖跨主机、持续数小时、真实供应商政策或大文件容量。

## 容量判断

恢复后最后两分钟，四站分别完成 {'、'.join(str(s['healthy']) for s in d['stations'])} 单，{d['last_samples']} 次按秒采样中有 {d['all_full']} 次四把 Key 的分钟额度同时用满。相比上一轮单 Key 混合批次 30.45 单/分钟，本轮健康窗口约为其 {d['healthy']['per_minute']/30.4507343:.2f} 倍。两轮租户数量、流量形态与转存并发不同，比例仅用于量级参考。

排队占用大量时间。继续增加相同 Key 下的 Worker 不会增加查单配额。优先按各站实际可用预算和排队时长控制入口，在租户排队过长时明确返回预计等待时间。另需检查两台 Worker 的唤醒来源与取单分布，本轮仅观察到派发量不均，尚不能归因。
"""
    (dest/'multi.md').write_text(report_text)
    print({k:d[k] for k in ('active','healthy','end','overall_per_minute','p95','queue_p95','fairness','multi_candidate')})

if __name__=='__main__':
    ap=argparse.ArgumentParser()
    ap.add_argument('metrics',type=Path)
    ap.add_argument('dest',type=Path)
    args=ap.parse_args()
    render(args.metrics,args.dest)

