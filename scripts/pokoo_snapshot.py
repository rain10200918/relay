"""Read only Pokoo's two anonymous public feeds. No credentials, order API or SQL writes."""
import argparse
import json
from pathlib import Path
from urllib.request import build_opener, HTTPRedirectHandler, ProxyHandler
from datetime import datetime
import os
import tempfile

ROOT = Path(__file__).resolve().parents[1]
GROUPS = {
    'Seedance 2.6': ('KOKO-seedance-2.6', 'KOKO-seedance-2.6-flash', 'seedance-2.6-dd', 'KOKO-VV-sd26'),
    'Seedance 2.5': ('KOKO-SD25-720p', 'KOKO-SD25-1080p', 'VVseedance2.5满血满参', 'MMseedance2.5-max',
                     'By2.5-1080p-max', 'KOKO-seedance-2.5-full'),
    'HappyWan': ('KOKO-Happywan720p', 'KOKO-happywan-FLQZ-720p', 'KOKO-happywan-FLQZ-1080p',
                 'KOKO-happy-720P', 'KOKO-happywan-MINI2', 'KOKO-happywan-480p', 'KOKO-happywan-720p'),
}
FAMILY = {k:g for g, keys in GROUPS.items() for k in keys}

class SameOrigin(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None

def feed(api):
    with build_opener(ProxyHandler({}),SameOrigin()).open('https://pokoo.wiki/api/public/'+api,timeout=12) as r:
        body = r.read(8_000_001)
        if len(body)>8_000_000: raise ValueError('feed too large')
        return json.loads(body)

def keep(x, fields):
    return {k:x[k] for k in fields.split() if k in x}

def snapshot(av, boot):
    out=keep(av, 'updatedAt windowMinutes bucketMinutes')
    if not datetime.fromisoformat(out['updatedAt'].replace('Z','+00:00')).tzinfo:
        raise ValueError('timestamp missing timezone')
    if not 0<out['bucketMinutes']<=out['windowMinutes']<=1440: raise ValueError('window')
    models={x['id']:x for x in boot['models'] if x['category']=='video' and x['id'] in FAMILY}
    items=[]
    for x in av['items']:
        k=x['id']
        if k not in FAMILY or x['category']!='video': continue
        m=models.get(k)
        if not m or x.get('billingMode')!=m.get('billingMode') or x['customerPrice']!=m['customerPrice']:
            raise ValueError('feeds inconsistent, preserving last snapshot')
        a=keep(x,'id name category customerPrice billingMode maintenance soldOut maintenanceNote healthStatus windowLabel hasSample isBusy isHighQueue isPeakCongested successRate failRate avgDurationSec avgDurationLabel')
        a['groupTag']=FAMILY[k]
        a['buckets']=[keep(b,'idx startIso endIso hasSample isBusy successRate avgSec avgLabel status') for b in x['buckets']]
        a['capabilities']=keep(m['capabilities'],'ratios durations minDuration maxDuration resolutions maxRefImages maxRefVideos maxRefAudios maxRefTotal maxRefVideoSeconds maxRefVideoTotalSeconds maxRefAudioSeconds maxRefAudioTotalSeconds promptLimit')
        a['durationPrices']=m.get('durationPrices',{})
        items.append(a)
    if len({x['id'] for x in items})!=len(items) or not items: raise ValueError('empty/duplicate IDs')
    out['items']=items
    return out

def main():
    ap=argparse.ArgumentParser()
    ap.add_argument('--offline',type=Path,help='local captures containing availability.json and bootstrap.json')
    ap.add_argument('--embed',action='store_true',help='update the checked-in offline sample for the next build')
    ap.add_argument('--profile',choices=['koko','pokoo','unified'],help='write to the isolated local demo or multi-site lab')
    args=ap.parse_args()
    if args.offline:
        d=snapshot(*(json.loads((args.offline/name).read_text()) for name in ('availability.json','bootstrap.json')))
    else:
        d=snapshot(feed('model-availability'),feed('bootstrap'))
    target=ROOT/'backend/internal/pokoodata/availability.json' if args.embed else ROOT/'.run/pokoo-public.json'
    if not args.embed and args.profile:
        target=ROOT/'.run'/{'koko':'mko','pokoo':'mpk','unified':'mfu'}[args.profile]/'.run/pokoo-public.json'
    target.parent.mkdir(parents=True,exist_ok=True)
    with tempfile.NamedTemporaryFile(mode='w',dir=target.parent,delete=False) as tmp:
        json.dump(d,tmp,ensure_ascii=False,allow_nan=False,separators=(',',':'))
        tmp.write('\n')
    os.replace(tmp.name,target)
    print('Pokoo',d['updatedAt'],len(d['items']),'public video variants. No routes or procurement terms modified.')

if __name__=='__main__': main()
