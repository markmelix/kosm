#!/bin/bash
set -eu
cd "$(dirname "$0")/.."
umask 077
tmp=$(mktemp -d /tmp/kosmpg.XXXXXXXX)
export PGDATA="$tmp/db" PGHOST="$tmp" PGDATABASE=postgres PGUSER=testadmin
PGPORT="$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')"
export PGPORT
unset PGSERVICE PGPASSWORD PGHOSTADDR
initdb -U testadmin --auth-local=trust --auth-host=reject --no-locale -E UTF8 >/dev/null
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -keyout "$PGDATA/server.key" -out "$PGDATA/server.crt" -subj '/CN=localhost' -addext 'subjectAltName=IP:127.0.0.1,DNS:localhost' 2>/dev/null
cat >"$PGDATA/pg_hba.conf" <<'HBA'
local all all trust
hostssl postgres kosm_provisioner 127.0.0.1/32 scram-sha-256
hostssl sameuser /^kosm_[0-9a-f]{32}$ 127.0.0.1/32 scram-sha-256
host all /^kosm_[0-9a-f]{32}$ all reject
HBA
pg_ctl -l "$tmp/log" -o "-k $tmp -h 127.0.0.1 -p $PGPORT -c ssl=on" start >/dev/null
trap 'pg_ctl -m fast stop >/dev/null && rm -rf "$tmp"' EXIT
test_key=$(openssl rand -hex 32)
psql -Xq -v ON_ERROR_STOP=1 <<SQL
CREATE ROLE kosm_provisioner LOGIN CREATEROLE PASSWORD '$test_key';
GRANT EXECUTE ON FUNCTION pg_control_system() TO kosm_provisioner;
SQL
export KOSM_LOCAL_TEST_CA="$PGDATA/server.crt"
export KOSM_LOCAL_TEST_CONFIG="$tmp/config.json"
cat >"$KOSM_LOCAL_TEST_CONFIG" <<JSON
{"test":{"systemId":"$(psql -XAtc 'SELECT system_identifier FROM pg_control_system()')","sameUserIsolationVerified":true,"namespace":"postgres","host":"127.0.0.1","port":$PGPORT,"user":"kosm_provisioner","password":"$test_key","key":"$(openssl rand -hex 32)","caFile":"$KOSM_LOCAL_TEST_CA"}}
JSON
go test -count=1 -v ./internal/postgres
