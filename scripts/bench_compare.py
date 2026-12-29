"""Compare two isolated runs from the JSON only. No server or credentials needed."""
import argparse
import json
from pathlib import Path
from statistics import mean


def summarize(root):
    def load(key):
        matches=sorted(root.glob('*'+key+'.json'))
        if not matches:
            raise ValueError(f'missing {key} under {root}')
        return json.loads(matches[-1].read_text())
    def stats(key):
        raw=load(key)
        return {k:raw[k] for k in ('n','c','ok','ok_rps','elapsed_s','p50_ms','p95_ms','p99_ms')}
    def audit(name):
        return load(name+'-audit')['window']
    def aggregate(inputs):
        return sum(r['ok'] for r in inputs)/sum(r['elapsed_s'] for r in inputs)
    key='video100' if list(root.glob('*video100r0.json')) else 'video128'
    video=[stats(name+'r'+str(r)) for r in range(2) for name in ['video8','video32',key]]
    keys=['img2c32-780','img1c32-1780','img2c128-2780','img2c32-3780']
    samples=[load(k+'-sample') for k in keys]
    imgs=[dict(stats(k),db_locks=s['lock'],active=s['active'],peak=s['peak'],
               share=(100*s['lock']/s['active'] if s['active'] else None)) for k,s in zip(keys,samples)]
    read=[dict(stats('read-'+mode+str(c)),mode=mode) for mode,levels in [
        ('balance',[32,128,256]),('models',[32,128,256]),('quote',[32,128,256]),('overview',[8,32])] for c in levels]
    dual=[imgs[i] for i in (0,2,3)]
    series=load('mixed-series')
    final=load('final-audit')
    normal=load('normal64')
    if (normal['c'],normal['n'],normal['ok'],normal['unique_ids'],normal['repeat'])!=(128,512,512,64,8):
        raise ValueError('expected 64 orders from 512 successful idempotent submissions')
    if normal.get('id_conflicts') or normal.get('missing_keys'):
        raise ValueError('idempotency violation')
    data={
        'normal':stats('normal64'),'normal_db':audit('normal'),
        'admission':audit('admission'),'mixed':audit('mixed'),'series':series['points'],
        'initial_polls':series['initial_poll_count'],'mixed_accept_s':series['accept_s'],
        'queue':load('queue-probe'),'queue_db':audit('probe'),'drain':load('drain'),
        'recovery':load('recovery'),'recovery_db':audit('recovery'),'media':audit('media'),
        'images':imgs,'video':video,'reads':read,'backpressure':load('backpressure')['status'],
        'image_rps':aggregate(dual),'video_rps':aggregate(video),
        'wait_share':100*sum(r['db_locks'] for r in dual)/sum(r['active'] for r in dual),
        'peak_wait':max(r['peak'] for r in dual),
        'match':load('match'),'final':final['window'],'global':final['global'],
        'locks':len(load('locks')),'lookup':load('query-plan')['variants']['uuid' if key=='video100' else 'text'],
    }
    data['recovery_seconds']=mean(x[1] for x in data['recovery']['retried'])
    recovery=data['recovery']
    if len(recovery['retried'])!=recovery['killed_leases'] or not all(
            t[0]==2 and t[2]=='succeeded' for t in recovery['retried']):
        raise ValueError('lost lease or duplicate transfer')
    if max(p['polls60'] for p in data['series'])>60 or max(p['occupied'] for p in data['series'])>8:
        raise ValueError('observed poll or concurrency limit violation')
    data['mixed_per_min']=60*data['mixed']['orders']/data['mixed']['close_span_s']
    return data


def compare(before,after):
    a,b=summarize(before),summarize(after)
    for section in ['normal_db','mixed','admission','queue_db','media','recovery_db','final']:
        for key in ('status','captured_mu','released_mu','authorized_mu','orders','accepted_published','routes',
                    'held_mu','refunded_mu','errors','unknown','pending','without_id'):
            if a[section][key]!=b[section][key]:
                raise ValueError(f'unmatched {section}.{key}')
    for key in ('backpressure','match','initial_polls'):
        if a[key]!=b[key]:
            raise ValueError(f'unmatched {key}')
    for key in ('killed_leases','frozen_during_crash_mu'):
        if a['recovery'][key]!=b['recovery'][key]:
            raise ValueError(f'unmatched recovery.{key}')
    for key in ('images','video','reads'):
        prev,cur=([(r['c'],r['n'],r['ok']) for r in data[key]] for data in (a,b))
        if prev!=cur:
            raise ValueError(f'unmatched loads in {key}')
    if a['global']!=b['global']:
        raise ValueError('final ledgers or global accounting checks differ')
    return [a,b]


if __name__=='__main__':
    ap=argparse.ArgumentParser()
    ap.add_argument('before',type=Path)
    ap.add_argument('after',type=Path)
    ap.add_argument('output',type=Path)
    args=ap.parse_args()
    result=compare(args.before,args.after)
    args.output.write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n')
    for group in result:
        print({k:group[k] for k in ['locks','image_rps','video_rps','wait_share','peak_wait','recovery_seconds','mixed_per_min']})
