#!/bin/sh
set -e
DSN="$MYSQL_USER:$MYSQL_PASSWORD@tcp($MYSQL_HOSTPORT)/fleet?parseTime=true"
charts-backfill --dataset uptime --days 30 --mysql-dsn "$DSN"
charts-backfill --dataset cve --days 30 --use-tracked-cves --mysql-dsn "$DSN"
if [ -n "$SEED_SQL" ]; then
  mysql --skip-ssl -h "${MYSQL_HOSTPORT%:*}" -u "$MYSQL_USER" -p"$MYSQL_PASSWORD" fleet -e "$SEED_SQL"
fi
echo "seed finished"
