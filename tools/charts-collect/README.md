# charts-collect

Fetches live data from a Fleet instance via the REST API and writes chart rows
into a local database. Designed to run hourly via cron.

## What it collects

- **Uptime** — fetches currently online hosts and ORs them into the current
  hour's `host_scd_data` row (`dataset='uptime'`).
- **CVE** — fetches per-host vulnerabilities, inverts into per-CVE host
  bitmaps, and reconciles into `host_scd_data` (`dataset='cve'`). Unchanged
  CVEs keep their open row; changed bitmaps close the prior-day row and open
  a new one for today; intra-day changes overwrite today's row via ODKU.

## Usage

```bash
go run ./tools/charts-collect \
  --fleet-url https://dogfood.fleetdm.com \
  --fleet-token <token>

go run ./tools/charts-collect \
  --fleet-url https://dogfood.fleetdm.com \
  --fleet-token <token> \
  --mysql-dsn "fleet:fleet@tcp(localhost:3306)/fleet"
```

## Flags and env vars

| Flag | Env | Description |
|------|-----|-------------|
| `--fleet-url` | `FLEET_URL` | Fleet server URL (required) |
| `--fleet-token` | `FLEET_TOKEN` | Fleet API token (required) |
| `--mysql-dsn` | `MYSQL_DSN` | Full MySQL DSN |

If `--mysql-dsn` / `MYSQL_DSN` is not set, the DSN is assembled from the same
env vars used by the fleet server (so the same values can be reused, e.g. via
Render `fromService`):

- `FLEET_MYSQL_ADDRESS`
- `FLEET_MYSQL_USERNAME`
- `FLEET_MYSQL_PASSWORD`
- `FLEET_MYSQL_DATABASE`

## Notes

- SCD encoding constants (`9999-12-31` open sentinel, batch size) mirror
  `server/chart/internal/mysql/data.go`. Keep in sync when either side changes.
- Errors in one collector (uptime/cve) are logged but do not block the other.
- The CVE rows go to `host_scd_data`, where the server kept them before it
  stored each distinct host set once (`host_scd_sets`, `host_scd_refs`). The
  server reads them as history, closes the open ones each time it collects,
  then converts them into its own tables up to where its rows start and
  deletes them, and charts only the CVEs it collected itself. Use this tool's CVE data
  on a database no Fleet server collects CVE data into.
- The CVE rows cover every vulnerable CVE the API reports on a host. The
  in-server collector records only the CVEs of tracked software and operating
  systems, and the chart counts every CVE with a row in its window unless a
  software category is selected. On a database fed by this tool the unfiltered
  chart therefore includes CVEs the server would not collect, and a category
  filter leaves them out.
