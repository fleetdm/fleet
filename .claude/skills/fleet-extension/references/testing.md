# Testing and QA

A table is ready for review when each part below is done, or listed in the pull request as not done.

## 1. Unit tests

```bash
go test -race ./orbit/pkg/table/<name>/...
```

- **Parse real output.** Save what the tool or file really contained as a fixture in `testdata/`, one for each version and platform you support. Remove names, emails, and serial numbers. An invented fixture only proves that the parser matches your guess.
- **Test the failures**: missing tool, non-zero exit, timeout, empty output, cut-off output, a format you don't recognize.
- **Test hostile input** if users control it: a symlink, a FIFO, a huge file, a file owned by someone else, a `WHERE` value that starts with `-`.
- **Keep parsing out of platform-specific files.** CI runs the tests on Linux, so a test in a `_darwin.go` package never runs there. Put the OS calls in `<name>_darwin.go` and the parsing in a file that builds everywhere, with a `<name>_other.go` stub if needed. `orbit/pkg/table/apple_accounts` is laid out this way.

## 2. It builds everywhere

A missing build tag breaks someone else's platform. Run these at the same time:

```bash
for os in darwin linux windows; do CGO_ENABLED=0 GOOS=$os go build -o /dev/null ./orbit/pkg/table/<name>/ & done; wait
go vet ./orbit/pkg/table/... && make lint-go-incremental
```

The linter needs `golangci-lint` at the version CI uses. If it's missing, install it with the `go install …golangci-lint@…` line in `.github/workflows/golangci-lint.yml`. It compares with `origin/main`, so sync your fork's `main` first.

Then build the harness for each platform the table supports (`make fleetd-tables-linux`, `fleetd-tables-windows`, `fleetd-tables-darwin_arm64`).

## 3. Real osquery

`orbit/cmd/fleetd_tables` is every fleetd table in one `.ext`, so you can test without building an installer:

```bash
go build -o /tmp/fleetd_tables.ext ./orbit/cmd/fleetd_tables
Q=.claude/skills/fleet-extension/scripts/query.sh
bash $Q /tmp/fleetd_tables.ext "SELECT * FROM <name>"
JSON=1 bash $Q /tmp/fleetd_tables.ext "SELECT * FROM <name>"        # shows empty vs. missing values
```

Run these, and read the results rather than only checking that there are some:

| Query | What it catches |
|---|---|
| `SELECT * FROM t` | Compare every column with the real source, by hand, on one host |
| `SELECT typeof(col), col FROM t` | Numbers declared as text, overflow |
| `WHERE key = 'x'`, `key IN ('x','y')`, `key != 'x'`, `key LIKE 'x%'` | Constraint bugs. Each has to match filtering the full output yourself |
| `SELECT u.username, t.* FROM users u JOIN t USING (uid)` | Slow repeated calls, UID format |
| `SELECT COUNT(*), COUNT(DISTINCT key) FROM t` | Duplicate rows |
| Every example in the YAML file | Examples that don't run |
| The policy, on a host that passes, one that fails, and one where the source can't be read | A policy that passes because of an error |

Then run them as root, with `sudo bash $Q …`. It's still a throwaway osquery, so the installed agent doesn't change.

`sudo orbit shell` works for a standalone extension (`-- --extension <file>.ext --allow_unsafe`), but not for `fleetd_tables.ext`: the shell already loads the installed fleetd's tables, so the names conflict and yours is rejected.

No Linux machine? `query_linux.sh` runs the Linux build as root in a container, which is also the easiest place to try hostile files:

```bash
GOOS=linux CGO_ENABLED=0 go build -o /tmp/fleetd_tables_linux.ext ./orbit/cmd/fleetd_tables
cat >/tmp/setup.sh <<'SETUP'
echo '…' >/home/ann/.example.conf
ln -s /etc/shadow /home/bob/.example.conf
SETUP
bash .claude/skills/fleet-extension/scripts/query_linux.sh /tmp/fleetd_tables_linux.ext "SELECT * FROM <name>" /tmp/setup.sh
```

Containers have no systemd, desktop, or real disks, so say in the pull request that it was a container.

## 4. Real fleetd

Do this at least once before asking for a merge. Build a fleetd that has your table, and enroll a test host or VM: `tools/tuf/test/README.md` and `docs/Contributing/getting-started/run-locally-built-fleetd.md`. Then check that:

- A live query from Fleet returns the rows, and a saved report collects them.
- orbit's log has no new errors, and orbit doesn't restart.
- The policy gives the right answer in the Fleet UI.
- It works with the latest *released* Fleet server. New fleetd versions have to support older servers.

## 5. Conditions that change the answer

| Condition | Why |
|---|---|
| Root/SYSTEM, compared with your own account | It always runs as root in production |
| The software isn't installed | Has to be zero rows, with no error |
| Nobody is logged in, and two or more users | Session data, per-user loops |
| Without Full Disk Access (macOS) | Has to be an error, not zero rows |
| Another system language | Text parsing breaks |
| Oldest and newest OS version you claim to support | Formats and paths change |
| Offline | Hidden network calls |

## 6. Cost

```bash
time bash $Q /tmp/fleetd_tables.ext "SELECT COUNT(*) FROM <name>"
```

Subtract the time `SELECT 1` takes. Over a second needs a reason, and over ten needs a different design. Test the worst host you can find or fake: many users, a large home directory, thousands of rows.

## Record it

Keep notes like this, for the pull request:

```
macOS 26.5 (arm64), as root, fleetd_tables harness: 4 rows, match `tool --list`
Ubuntu 24.04 (arm64, container): 0 rows, tool not installed
Windows: builds, not run
```
