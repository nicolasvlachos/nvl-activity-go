#!/usr/bin/env bash
# Runs Studio at https://nvl-activity.test through Laravel Herd.
# Usage: studio.sh up | down | password | reset | run COMMAND...
set -euo pipefail
cd "$(dirname "$0")"
umask 077
export LC_ALL=C
site=nvl-activity port=18497 dbport=54397
data="$PWD/.studio"

load() {
  [[ -f "$data/env" ]] || { echo 'Run "studio.sh up" first.' >&2; exit 1; }
  set -a; source "$data/env"; set +a
}
free() { ! lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1 || { echo "Port $1 is in use." >&2; exit 1; }; }
# Only stop a process that is still the one this script started.
stop() {
  local file="$data/$1.pid" pid
  [[ -f "$file" ]] || return 0
  pid="$(cat "$file")"
  if [[ "$(ps -o command= -p "$pid" 2>/dev/null)" == "$data/studio $2"* ]]; then
    kill -INT "$pid"
    for _ in {1..100}; do kill -0 "$pid" 2>/dev/null || break; sleep 0.1; done
  fi
  rm -f "$file"
}
background() {
  nohup "$data/studio" $2 >>"$data/$1.log" 2>&1 </dev/null &
  echo $! >"$data/$1.pid"
}
down() {
  [[ -d "$data" ]] || return 0
  if [[ -f "$data/proxied" ]]; then herd unproxy "$site" >/dev/null; rm "$data/proxied"; fi
  stop web serve; stop worker queue:work; stop schedule schedule:work
  if [[ -f "$data/db/postmaster.pid" ]]; then pg_ctl -D "$data/db" -m fast stop >/dev/null; fi
}
up() {
  down
  free "$port"; free "$dbport"
  if [[ -e "$HOME/Library/Application Support/Herd/config/valet/Nginx/$site.test" ]]; then
    echo "Herd already has a site called $site.test." >&2; exit 1
  fi
  mkdir -p "$data/files"
  if [[ ! -f "$data/env" ]]; then
    cat >"$data/env" <<ENV
APP_KEY=base64:$(openssl rand -base64 32)
STUDIO_PASSWORD=$(openssl rand -hex 16)
STUDIO_URL=https://$site.test
STUDIO_PORT=$port
STUDIO_FILES="$data/files"
DATABASE_URL="postgres://studio@127.0.0.1:$dbport/postgres?sslmode=disable"
ENV
  fi
  load
  go build -o "$data/studio" .
  if [[ ! -d "$data/db" ]]; then initdb -D "$data/db" -U studio -A trust >/dev/null; fi
  trap down ERR
  pg_ctl -D "$data/db" -w -l "$data/db.log" -o "-c listen_addresses=127.0.0.1 -p $dbport -c unix_socket_directories=''" start >/dev/null
  "$data/studio" migrate
  background web serve; background worker queue:work; background schedule schedule:work
  for _ in {1..100}; do curl -fsS -o /dev/null "http://127.0.0.1:$port/" 2>/dev/null && break; sleep 0.1; done
  herd proxy "$site" "http://127.0.0.1:$port" --secure >/dev/null
  touch "$data/proxied"
  trap - ERR
  echo "Open https://$site.test and sign in as editor or viewer. For the password: ./studio.sh password"
}
case "${1:-}" in
  up) up ;;
  down) down ;;
  password) load; echo "$STUDIO_PASSWORD" ;;
  reset) down; rm -rf "$data"; echo 'Removed the Studio database, uploads and password.' ;;
  run) load; shift; exec "$data/studio" "$@" ;;
  *) sed -n 2,3p "$0"; exit 1 ;;
esac
