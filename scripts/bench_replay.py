"""Replay an already settled burst through both API replicas. Never target another lab."""
import concurrent.futures
import json
from pathlib import Path
import subprocess
import urllib.error
import urllib.request

import bench_run as b


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def snapshot():
    return json.loads(subprocess.check_output(
        ['psql','-XqAt','-v','ON_ERROR_STOP=1','-f',Path(__file__).with_name('bench_audit.sql')],
        env=b.ENV))


def main():
    b.db = b.connect()
    b.ensure()
    b.idle()
    original = json.loads(sorted(b.RESULTS.glob('*-normal64.json'))[-1].read_text())
    final = json.loads(sorted(b.RESULTS.glob('*-final-audit.json'))[-1].read_text())
    before = snapshot()
    assert before['global'] == final['global'] and before['global']['orders'] == 4885
    prefix = original['prefix'] + '-'
    keys = dict(b.rows("select idem_key,id::text from tasks where starts_with(idem_key,%s) and status='succeeded'", (prefix,)))
    assert len(keys) == 64 and set(keys) == {prefix + str(i) for i in range(64)}
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())

    def replay(item):
        key, duration = item
        body = dict(model='seedance-2.6',prompt='本地压测',aspect_ratio='16:9',route_class='standard',
                    duration=duration,resolution='720p',references=[])
        req = urllib.request.Request(b.URL+'/v1/videos',json.dumps(body).encode(),
                    headers={'Content-Type':'application/json','Idempotency-Key':key,
                             'Authorization':'Bearer '+b.ENV['RELAY_API_KEY']})
        try:
            with client.open(req,timeout=30) as res:
                assert duration == 5 and res.status == 202
                assert json.load(res)['id'] == keys[key]
                return res.status
        except urllib.error.HTTPError as err:
            with err:
                assert duration == 6 and err.code == 409
                assert json.load(err)['error']['code'] == 'idempotency_conflict'
                return err.code

    with concurrent.futures.ThreadPoolExecutor(max_workers=128) as pool:
        jobs = [(key,d) for d in ([5]*8+[6]) for key in keys]
        codes = list(pool.map(replay,jobs))
    assert codes.count(202) == 512 and codes.count(409) == 64
    b.ensure()
    b.idle()
    after = snapshot()
    assert after['global'] == before['global']
    for k in ('status','orders','events','routes','accepted_published','captured_mu','authorized_mu','released_mu'):
        assert after['window'][k] == before['window'][k], k
    assert b.value('select count(*) from app_delivery where done_at is null') == 0
    assert b.value('select deadlocks from pg_stat_database where datname=current_database()') == 0
    result = dict(replay_202=codes.count(202),conflicting_409=codes.count(409),original_ids=len(keys),
                  unchanged_audit=True,deadlocks=0,instances_ready=len(b.command('status')))
    b.save('live-audit',after)
    b.save('replay-check',result)
    print('PASS',result)


if __name__ == '__main__':
    main()
