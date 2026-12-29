#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
d=.run/cp/next
mkdir -p "$d"/{bin,work,logs}
f=$d/work/720p.mp4
if [[ ! -f "$f" ]]; then
  ffmpeg -nostdin -loglevel error -f lavfi -i 'testsrc2=size=1280x720:rate=30:duration=15' -an -c:v libx264 -threads 2 -preset veryfast -pix_fmt yuv420p -b:v 4000k -maxrate 4400k -bufsize 8000k -movflags +faststart -n "$d/work/stage.mp4"
  mv "$d/work/stage.mp4" "$f"
fi
ffprobe -v error -show_entries stream=codec_name,width,height,r_frame_rate,nb_frames:format=duration,size,bit_rate -of json "$f" > "$d/work/media.json"
ffmpeg -v error -xerror -threads 2 -i "$f" -f null -
python3 - <<'PY'
from pathlib import Path
import hashlib,json
p=Path('.run/cp/next/work/media.json')
m=json.loads(p.read_text())
v=m['streams'][0]
assert (v['codec_name'],v['width'],v['height'],v['nb_frames'])==('h264',1280,720,'450')
assert 6000000<=int(m['format']['size'])<=9500000 and float(m['format']['duration'])==15
m['sha256']=hashlib.sha256(p.with_name('720p.mp4').read_bytes()).hexdigest()
p.write_text(json.dumps(m,indent=1))
print(m)
PY
