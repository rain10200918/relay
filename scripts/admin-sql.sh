#!/usr/bin/env bash
# Generates SQL on stdout only. No DB connection or .env loading.
set +x
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ -x .run/go/bin/go ]]; then
  export PATH="$PWD/.run/go/bin:$PATH" GOCACHE="$PWD/.run/gocache" GOMODCACHE="$PWD/.run/mod" GOPATH="$PWD/.run/gopath"
fi
IFS= read -r -p '管理员名称  ' name
IFS= read -r -p '管理员邮箱  ' email
IFS= read -r -s -p '登录密码（10～128 个字符）  ' password
printf '\n' >&2
IFS= read -r -s -p '再次输入密码  ' repeat
printf '\n' >&2
if [[ "$password" != "$repeat" ]]; then
  echo '两次密码不一致' >&2
  exit 1
fi
cd backend
printf '%s\n' "$name" "$email" "$password" | go run -mod=readonly ./tools/adminsql/cmd
