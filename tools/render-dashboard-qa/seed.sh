#!/bin/sh
set -e
DSN="$MYSQL_USER:$MYSQL_PASSWORD@tcp($MYSQL_HOSTPORT)/fleet?parseTime=true"
run_sql() {
  mysql --skip-ssl -h "${MYSQL_HOSTPORT%:*}" -u "$MYSQL_USER" -p"$MYSQL_PASSWORD" fleet -e "$1"
}
# One-time seeding: set SEED_SQL, run once, then clear it.
if [ -n "$SEED_SQL" ]; then
  run_sql "$SEED_SQL"
  charts-backfill --dataset uptime --days 30 --mysql-dsn "$DSN"
  charts-backfill --dataset cve --days 30 --use-tracked-cves --mysql-dsn "$DSN"
fi
# Simulated hosts overwrite some seeded rows when they check in; reapply them.
if [ -n "$REPEAT_SQL" ]; then
  run_sql "$REPEAT_SQL"
fi
# Ad hoc shell for one-off data shaping; DSN and run_sql are available to it.
if [ -n "$SEED_SCRIPT" ]; then
  eval "$SEED_SCRIPT"
fi
echo "seed finished"
