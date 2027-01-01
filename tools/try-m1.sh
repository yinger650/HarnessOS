#!/usr/bin/env bash
# Disposable foreground demo for the macOS archive and local builds.
set -eu
umask 077
if [ "$#" -gt 1 ] || { [ "$#" = 1 ] && [ "$1" != --check ]; }; then
  printf '%s\n' 'Usage: bash try-m1.sh [--check]' >&2
  exit 2
fi
here="$(cd "$(dirname "$0")" && pwd -P)"
bin="${HOS_BIN_DIR:-$here}"
if [ ! -x "$bin/hos" ] && [ -x "$here/../dist/hos" ]; then bin="$here/../dist"; fi
for app in hos hosd hos-demo; do
  test -x "$bin/$app" || { printf '%s\n' "缺少 $app，请先运行 make build 或在完整的解压目录内试用。" >&2; exit 1; }
done
tmp="$(mktemp -d /tmp/harnessos-demo.XXXXXXXX)"
HOS_HOME="$(cd "$tmp" && pwd -P)"
export HOS_HOME
"$bin/hosd" --foreground &
daemon=$!
cleanup() {
  trap - EXIT INT TERM HUP
  if kill -0 "$daemon" 2>/dev/null; then kill -TERM "$daemon" 2>/dev/null || true; fi
  wait "$daemon" || true
  printf '%s\n' "本次试用已停止。独立数据目录保留在 $HOS_HOME"
}
trap cleanup EXIT
trap 'exit 0' INT TERM HUP
i=0
until "$bin/hos" doctor >/dev/null 2>&1; do
  i=$((i+1))
  if [ "$i" -gt 150 ] || ! kill -0 "$daemon" 2>/dev/null; then
    printf '%s\n' '本机服务未就绪，请查看上方启动信息。' >&2
    exit 1
  fi
  sleep 0.1
done
"$bin/hos-demo" --manifest >"$HOS_HOME/demo.json"
"$bin/hos" validate "$HOS_HOME/demo.json" >/dev/null
"$bin/hos" apply -f "$HOS_HOME/demo.json" >/dev/null
"$bin/hos" start demo-brief >/dev/null
if [ "${1:-}" = --check ]; then
  i=0
  until "$bin/hos" page demo-brief | grep -Eq '"state":"(working|needs_review)"'; do
    i=$((i+1))
    if [ "$i" -gt 60 ]; then printf '%s\n' '超时，未收到原生服务简报。' >&2; exit 1; fi
    sleep 0.2
  done
  "$bin/hos" stop demo-brief >/dev/null
  printf '%s\n' 'PASS demo-brief'
  exit 0
fi
printf '%s\n' '服务 demo-brief 已启动。请在这台 Mac 的浏览器中打开下面的一次性链接（60 秒内有效），不要转发。'
"$bin/hos" ui
printf '\n%s\n' "独立的试用目录为 $HOS_HOME" '按回车生成新链接，按 Ctrl+C 停止本次试用。'
while IFS= read -r _; do "$bin/hos" ui; done
