"""Reconstruct occupancy, cohorts and service rates from terminal rows. Python standard library."""
import argparse, csv, gzip, json, math
from datetime import datetime
from pathlib import Path
from statistics import quantiles, mean

def read(path):
    return json.loads(path.read_text())
def seconds(stamp):
    return datetime.fromisoformat(stamp).timestamp()
def distribution(values):
    if not values:return {}
    p=quantiles(values,n=100,method='inclusive') if len(values)>1 else values*99
    return dict(n=len(values),mean=round(mean(values),5),p50=round(p[49],5),p95=round(p[94],5),
                p99=round(p[98],5),max=round(max(values),5))
def rows(root):
    result=[]
    with gzip.open(root/'orders.csv.gz','rt',newline='') as f:
        for row in csv.DictReader(f):
            assert row['status']=='succeeded' and row['state']=='succeeded' and row['attempt_no']=='1'
            c,s,done,d=map(seconds,[row['created_at'],row['sent_at'],row['finished_at'],row['terminal_at']])
            assert c<=s<=done<=d and done-s>=299
            result.append((c,s,done,d,row['client']))
    assert len({p[-1] for p in result})==len(result)==read(root/'audit.json')['delivered']
    return result
def peak(times):
    current=high=0
    for _,change in sorted((t,inc) for start,end in times for t,inc in ((start,1),(end,-1))):
        current+=change
        high=max(current,high)
    assert current==0
    return high

def volume(data):
    interval=max(r[1] for r in data)-min(r[1] for r in data)
    return dict(peak_generating=peak((s,done) for _,s,done,*_ in data),
                peak_waiting=peak((c,s) for c,s,*_ in data),
                peak_open=peak((c,d) for c,_,_,d,_ in data),
                sent_span_s=round(interval,3),sent_per_s=round((len(data)-1)/interval,4) if interval>0 else None)
def count(data,start,end,field):
    return sum(start<=r[field]<end for r in data)

def compute(results):
    output={}
    for key in ('inflight','saturation','steady','lower','confirm','safe'):
        root=results/key
        if not (root/'audit.json').is_file():continue
        data=rows(root)
        report=output[key]=volume(data)
        if key not in ('steady','lower','confirm','safe'):continue
        stages=report['stages']=[]
        for rate in {'steady':(2,3,4,5),'lower':(1,2,3),'confirm':(3,),'safe':(2,)}[key]:
            prefix=f'{key}-rate{rate}-'
            cohort=[r for r in data if r[-1].startswith(prefix)]
            h=read(root/f'rate{rate}/http/summary.json')
            start=seconds(h['start'].replace('Z','+00:00'))
            duration=h['duration_s']
            assert len(cohort)==h['create']['ok'] and h['wall']==300 and duration==(840 if key in ('safe','confirm') else 420)
            end=start+duration
            recent=end-90
            q=distribution([s-c for c,s,*_ in cohort])
            delivery=distribution([d-c for c,s,done,d,_ in cohort])
            active=sum(s<=end<done for _,s,done,*_ in data)
            queued=sum(c<=end<s for c,s,*_ in data)
            on_time=(not h['interrupted'] and h['create']['scheduled']==h['create']['ok']==rate*duration
                     and not h['create']['dropped'])
            tail_sent=count(data,recent,end,1)
            tail_out=count(data,recent,end,3)
            own_out=count(cohort,recent,end,3)
            good=on_time and q['p95']<=5 and queued<=rate*5 and min(own_out,tail_out)>=.95*90*rate
            stages.append(dict(rate=rate,ok=len(cohort),planned=h['create']['scheduled'],dropped=h['create']['dropped'],
                queue_s=q,delivery_s=delivery,active_at_end=active,waiting_at_end=queued,tail_dispatch_per_s=round(tail_sent/90,4),
                tail_delivered_per_s=round(tail_out/90,4),cohort_tail_per_s=round(own_out/90,4),accepted=good,
                minutes=[dict(end_s=t,queue=sum(c<=start+t<s for c,s,*_ in data),
                    active=sum(s<=start+t<done for _,s,done,*_ in data),
                    dispatched=count(data,start+t-60,start+t,1),shipped=count(data,start+t-60,start+t,3))
                    for t in range(60,int(duration)+1,60)]))
        report['highest_passing_rate']=max([0]+[x['rate'] for x in stages if x['accepted']])
        report['continuous_rate']=0
        for x in stages:
            if not x['accepted']:break
            report['continuous_rate']=x['rate']
        report['criteria']='uninterrupted, all planned creates succeed, cohort queue P95 <= 5s, waiting at cutoff <= 5s of arrivals, last 90s shipped from the same cohort >= 95% of target'
    for key in ('reverse','reverse-repeat'):
        if (results/key/'audit.json').exists():
            output[key]=reverse(results/key)
    return output

def reverse(root):
    groups={}
    with gzip.open(root/'orders.csv.gz','rt',newline='') as f:
        for row in csv.DictReader(f):
            groups.setdefault((row['tenant'],row['client']),[]).append(row)
    assert len(groups)==12
    gaps=[]
    direct=0
    for group in groups.values():
        group.sort(key=lambda r:int(r['attempt_no']))
        if root.name=='reverse' and group[0]['client'] not in ('reverse-live-0','reverse-live-1'):
            assert len(group)==1
            r=group[0]
            assert (r['attempt_no'],r['station'],r['state'])==('1','STC-01','succeeded')
            direct+=1
            continue
        assert [(r['attempt_no'],r['station'],r['state']) for r in group]==[
            ('1','POK-02','rejected'),('2','STC-01','succeeded')]
        a,b=group
        assert not a['upstream_id'] and int(a['purchase_mu'])==int(a['invoice_mu'])==0
        assert b['upstream_id'] and b['status']=='succeeded'
        gap=seconds(b['sent_at'])-seconds(a['finished_at'])
        assert gap>=0
        gaps.append(gap)
    probes=sorted(root.glob('*/recovery.json'))
    assert len(probes)==(1 if root.name=='reverse' else 6)
    assert (direct,len(gaps))==((10,2) if root.name=='reverse' else (0,12))
    return dict(pairs=len(gaps),direct=direct,switch_s=distribution(gaps),
                marker_removed_s=mean(read(p)['starcreate_visible_after_s'] for p in probes))

if __name__=='__main__':
    cli=argparse.ArgumentParser()
    cli.add_argument('results',type=Path)
    print(json.dumps(compute(cli.parse_args().results),indent=1))
