"""Prepare the original 25-migration worker, changing only local lab wiring and the simulator."""
from pathlib import Path
from hashlib import sha256
import shutil
import sys
import subprocess
from zipfile import ZipFile

def prepare(archive):
    root = Path(__file__).resolve().parents[1]
    target = root / '.run/real/baseline'
    if sha256(archive.read_bytes()).hexdigest() != '805e95a46b97607eba6a8723dd0a7ad67ba315446cb6ff7ed1571d78e5ee29c2':
        raise ValueError('unexpected baseline archive')
    target.mkdir(mode=0o700, parents=True, exist_ok=False)
    with ZipFile(archive) as z:
        for entry in z.namelist():
            if entry.startswith('relay/backend/'):
                z.extract(entry, target)
    for name in ('internal/infrastructure/postgres/pool.go', 'testkit/balancer/main.go',
                 'internal/provider/pokoo/mock.go', 'internal/provider/pokoo/persistence.go'):
        shutil.copyfile(root/'backend'/name, target/'relay/backend'/name)
    (target/'verified').write_text('migration 25\n')



def prepare_pilot(archive=None):
    root = Path(__file__).resolve().parents[1]
    target = root / '.run/real/pilot-backend'
    target.parent.mkdir(parents=True, exist_ok=True)
    # The pilot patch targets the previous release. Applying it directly
    # to a later worker would either fail or mix the two schedulers.
    from serial_lab import BUNDLE
    archive = archive or root.parent / 'outputs/映流Relay-V3.1-成本优先与长任务调度源码.zip'
    if sha256(archive.read_bytes()).hexdigest() != BUNDLE:
        raise ValueError('expected the cost-default release for --pilot')
    target.mkdir(mode=0o700, exist_ok=False)
    with ZipFile(archive) as z:
        for entry in z.namelist():
            if entry.startswith('relay/backend/') and not entry.endswith(('_test.go', '/')):
                dest = target / Path(entry).relative_to('relay/backend')
                dest.parent.mkdir(parents=True, exist_ok=True)
                dest.write_bytes(z.read(entry))
    patch = (root / 'scripts/real_pilot.patch').read_bytes()
    subprocess.run(['git', 'apply', '--no-index', '-p1', '-'], cwd=target, input=patch, check=True)
    (target / 'verified').write_text('dispatch pilot\n')


if __name__ == '__main__':
    if len(sys.argv) in (2, 3) and sys.argv[1] == '--pilot':
        prepare_pilot(Path(sys.argv[2]) if len(sys.argv) == 3 else None)
    elif len(sys.argv) == 2:
        prepare(Path(sys.argv[1]))
    else:
        raise SystemExit('provide a migration-25 archive or --pilot [cost-default.zip]')
