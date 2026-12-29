"""Stream the *lab* Worker's full route trace into gzip during long runs.
The sibling text log retains route headers for Watch's per-worker counters.
"""
from pathlib import Path
import gzip, os, threading

def compressed_log(path: Path):
    raw=path.with_suffix('.log.gz')
    if path.is_symlink() or raw.is_symlink():
        raise ValueError('unsafe log path')
    read,write=os.pipe()
    def consume():
        with os.fdopen(read,'rb') as incoming, path.open('ab',buffering=0) as index:
            try:
                with gzip.open(raw,'ab',compresslevel=1) as archive:
                    for line in incoming:
                        try:
                            archive.write(line)
                        except OSError:
                            index.write(line)
                            raise
                        head,sep,_=line.partition(b' candidates=')
                        index.write(head+b'\n' if sep and b'route attempt=' in head else line)
            except OSError:
                index.write(b'long-run archive error, continuing raw trace\n')
                for line in incoming:
                    index.write(line)
    # Non-daemon ensures shutdown drains the pipe and flushes the gzip trailer.
    threading.Thread(target=consume,daemon=False,name='relay-lab-log').start()
    return os.fdopen(write,'wb')

