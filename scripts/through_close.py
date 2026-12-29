"""Read-only audit over archived private DBs. Reap verified disposable test copies only on explicit --finish-s3."""
import through_audit
from through_run import *

def close(tag,finish=False):
    folder=RESULT/tag
    with contextlib.closing(saved(tag)) as c:
        if finish:
            assert not (folder/'s3.json').exists()
            Rolling(tag).collect(c,True)
        stats=through_audit.audit(c,folder,BASE/'archives'/archive_id(tag))
        note(tag,stats['generated'],stats['purchase_mu'],stats['open_exceptions'])
        assert through_audit.verify(folder)==stats

if __name__=='__main__':
    with serial():
        for arg in sys.argv[1:]:
            if arg!='--finish-s3':close(arg,'--finish-s3' in sys.argv)

