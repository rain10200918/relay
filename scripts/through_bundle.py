"""Create self-contained, reproducible evidence archives without runtime secrets."""
import argparse, hashlib, json, re, subprocess, sys, tempfile, zipfile
from pathlib import Path

ROOT=Path(__file__).resolve().parents[1]
BASE=ROOT/'.run/cp/next'
OUT=ROOT.parent/'outputs'
PREFIX='映流Relay-V3.1-真实视频'
SCRIPTS=('cap_recompute cap_limits cap_pair cap_ambiguity cap_steps through_recompute '
         'through_halt through_audit through_permits through_interruption through_continuity through_stats')
EXPORT=set(('selection.json ambiguity.json audit.json before-restart.json children.jsonl cooldown.json '
    'decode.json decoders.json end.json events.csv final.json host.jsonl interruption.json limits.json objects.csv '
    'orders.csv.gz pause.json permits.csv.gz phase.json queries.json receipt-apply.json receipt-dry.json '
    'receipts.json rejected.json resources.jsonl resume.jsonl retry.json run.json runtime.json s3.json '
    'storage.jsonl summary.json supplier.csv.gz supplier.json timeline.jsonl').split())
BASELINE='df2b304e15f69594bc3f3c0ed3316dee57c46fa82edb26d927cb2eda28f704a2'

def sha(p):
    with p.open('rb') as f:
        return hashlib.file_digest(f,'sha256').hexdigest()

def safe(f):
    assert f.is_file() and not f.is_symlink() and f.resolve()==f and f.is_relative_to(ROOT)
    assert not set(f.relative_to(ROOT).parts)&{'.git','node_modules','.env','.aws','.cache','s3-config'}
    assert f.suffix not in {'.key','.pem','.cer','.crt','.p12','.pfx'}
    return f

def source(archive):
    files=subprocess.check_output(['git','ls-files','-co','--exclude-standard','-z'],cwd=ROOT)
    with zipfile.ZipFile(archive,'w',zipfile.ZIP_DEFLATED,compresslevel=6) as z:
        for f in sorted(set(files.decode().strip('\0').split('\0'))):
            assert not f.startswith('.run/') and (not f.startswith('.env') or f=='.env.example')
            z.write(safe(ROOT/f),'relay/'+f)
        for name in ['backend/db/29_route_snapshot.sql','backend/db/30_forecast_index.sql','scripts/through_suite.sh',
                     'scripts/through_report.html','scripts/through_recompute.py','backend/testkit/capramp/main.go']:
            assert 'relay/'+name in z.namelist()

def html(data,path):
    template=(ROOT/'scripts/through_report.html').read_text()
    assert template.count('__RELAY_DATA__')==1
    clean=json.dumps(json.loads(data.read_bytes()),ensure_ascii=False,allow_nan=False,separators=(',',':')).replace('<',r'\u003c')
    path.write_text(template.replace('__RELAY_DATA__',clean))

def evidence(archive,results,summary,report,note):
    cases=json.loads((results/'selection.json').read_bytes())
    tags=set(cases['runs'])|{'cpu50'}|set(cases.get('supplementary',[]))
    with zipfile.ZipFile(archive,'w',zipfile.ZIP_DEFLATED,compresslevel=6) as z:
        for f in sorted(results.rglob('*')):
            parts=f.relative_to(results).parts
            if not f.is_file() or (len(parts)>1 and parts[0] not in tags):continue
            assert f.name in EXPORT,f
            z.write(safe(f),'results/'+str(f.relative_to(results)))
        for mod in SCRIPTS.split():
            z.write(safe(ROOT/'scripts'/(mod+'.py')),'scripts/'+mod+'.py')
        for name in ('capramp','fleetreplay'):
            rel='backend/testkit/'+name+'/recompute.py'
            z.write(safe(ROOT/rel),rel)
        for f in ('720p.mp4','probe.json','media.json'):
            z.write(safe(BASE/'work'/f),'fixture/'+f)
        z.write(safe(ROOT/'scripts/through_report.html'),'scripts/through_report.html')
        z.write(safe(summary),'computed.json')
        z.write(report,report.name)
        z.write(note,note.name)
        z.write(safe(BASE/'logs/test-final.log'),'validation/test-final.log')
        database=(BASE/'logs/test-final.log').read_text().strip().splitlines()[-1].split()[0]
        assert re.fullmatch(r'cp_test_\d+',database)
        records=(json.loads(x) for x in safe(BASE.parent/database/'go.jsonl').read_bytes().splitlines())
        rows=[{k:r[k] for k in ('Package','Time','Action','Test','Elapsed') if k in r}
              for r in records if r['Action'] in ('fail','skip','pass')]
        assert not any(r['Action']=='fail' for r in rows)
        z.writestr('validation/go-results.json',json.dumps(rows,indent=1))
        z.writestr('README.md',"""# 映流 Relay 本机实验数据

解压后在本目录用 Python 3.11 或更新版本运行。无需服务、密钥、第三方模块或网络。保留断言，禁止 -O。

    python3 -B scripts/through_recompute.py results --out check.json
    python3 -B scripts/through_interruption.py results/cpu50
    python3 -B scripts/through_permits.py results/h50 results/h100

对照 computed.json 和 check.json。不同 Python 版本的浮点统计末位可能略有差异。脚本遇到账本、订单、时序、S3 清单或版本配对证据矛盾时会报错。完整复算后还要看各组 flags 与长测 continuity 的 checks、warnings，数字能复现不等于全部性能指标达标。最终验收组列在 results/selection.json 中，其他试验用于解释故障和改动。

每个组的 run.json 记录二进制、发压计划和样片摘要。http/events.csv 按计划序号保存发出、延迟、状态与错误，timeline.jsonl 为秒级计数。orders.csv.gz 逐次保留订单、冻结、结算与采购，supplier.csv.gz 对应独立上游回执，permits.csv.gz 为 Redis 许可，objects.csv 为已验证交付清单。resources.jsonl、queries.json 和 runtime.json 分别记录主机采样、数据库语句统计和进程计数。数据库聚合指标、模拟器回执和 Redis 许可均以已导出脱敏事实为界，未包含任何真实服务凭据、原始数据库或测试环境文件。fixture 保存本次实际使用的合成无声视频，validation 保存回归结果。
""")
    with tempfile.TemporaryDirectory(dir=BASE/'logs') as d:
        with zipfile.ZipFile(archive) as z:
            assert z.testzip() is None
            z.extractall(d)
        d=Path(d)
        subprocess.run([sys.executable,'-B','scripts/through_recompute.py','results','--out','check.json'],check=True,cwd=d)
        assert json.loads((d/'check.json').read_bytes())==json.loads(summary.read_bytes())
        assert sha(d/'fixture/720p.mp4')==json.loads((d/'results/h100/run.json').read_bytes())['media']['sha256']

def main():
    assert __debug__
    old=OUT/'映流Relay-V3.1-容量验收源码.zip'
    assert sha(old)==BASELINE
    files=[OUT/(PREFIX+suffix) for suffix in ('交互报告.html','对照报告.md','验收源码.zip','实测数据与复算.zip')]
    report,note,src,raw=files
    summary=BASE/'logs/summary.json'
    html(summary,report)
    note.write_bytes((ROOT/'docs/throughput.md').read_bytes())
    source(src)
    evidence(raw,BASE/'results',summary,report,note)
    with zipfile.ZipFile(src) as z:assert z.testzip() is None
    (OUT/(PREFIX+'-SHA256.txt')).write_text(''.join(f'{sha(f)}  {f.name}\n' for f in files+[old]))
    print('Rechecked',[(f.name,f.stat().st_size) for f in files])
if __name__=='__main__':main()
