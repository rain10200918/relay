#!/bin/bash
# Dedicated single-node S3. Never inherits Snap, application bucket or user credentials.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
base=$PWD/.run/cp/next
w=$base/work
s=$w/s3-config
mkdir -p "$s" "$base/logs" "$base/bin"
image=seedance-seaweedfs:4.48-amd64-offline
export SNAP_STORAGE_FILE="$w/s3.json" S3_REGION=us-east-1 SSL_CERT_FILE="$s/server.crt"
if [[ ! -e "$w/seaweed.cid" ]];then
    test ! -e "$w/s3.json"
    python3 - <<'PY'
import json,secrets
from pathlib import Path
w=Path('.run/cp/next/work')
a,b=secrets.token_hex(12),secrets.token_hex(28)
(w/'s3.json').write_text(json.dumps(dict(STORAGE_LOCAL_ACCESS_KEY=a,STORAGE_LOCAL_SECRET_KEY=b,STORAGE_LOCAL_ENDPOINT='https://127.0.0.1:58443')))
(w/'s3-config/iam.json').write_text(json.dumps(dict(identities=[dict(name='relaytest',credentials=[dict(accessKey=a,secretKey=b)],actions=['Admin','Read','Write','List','Tagging'])])))
PY
    openssl req -x509 -nodes -newkey rsa:2048 -keyout "$s/server.key" -out "$s/server.crt" -days 7 -subj '/CN=localhost' -addext 'subjectAltName=IP:127.0.0.1,DNS:localhost' >"$base/logs/cert.log" 2>&1
    docker run --pull=never --platform linux/amd64 --name relay31-next-weed --label relay.next=self-hosted --cidfile "$w/seaweed.cid" \
     --memory 2400m --cpus 3 --log-opt max-size=20m --log-opt max-file=2 \
     -p 127.0.0.1:58443:8443 --mount type=bind,source="$s",target=/isolated,readonly \
     -v /data --entrypoint weed -d "$image" server -dir=/data -ip=127.0.0.1 -ip.bind=0.0.0.0 -s3 -s3.config=/isolated/iam.json \
     -s3.cert.file=/isolated/server.crt -s3.key.file=/isolated/server.key -s3.port.https=8443 \
     -master.volumeSizeLimitMB=128 -volume.max=68 -volume.fileSizeLimitMB=64 -master.vacuumIntervalSeconds=30 -master.garbageThreshold=0.25 >/dev/null
fi
id=$(cat "$w/seaweed.cid")
test "$(docker inspect -f '{{.Id}} {{index .Config.Labels "relay.next"}}' relay31-next-weed)" = "$id self-hosted"
if [[ "$(docker inspect -f '{{.State.Running}}' "$id")" != true ]];then docker start "$id" >/dev/null; fi
for i in {1..60};do if nc -z 127.0.0.1 58443 2>/dev/null && curl -s --cacert "$SSL_CERT_FILE" --max-time 3 -o /dev/null https://127.0.0.1:58443/; then break; fi; sleep 1; done
if [[ ! -s "$w/local-bucket.json" ]]; then
  "$base/bin/caps3" create
fi
"$base/bin/caps3" check
"$base/bin/caps3" probe |tee "$w/probe.json"
