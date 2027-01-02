# Writing table code

- [What osquery does with your table](#what-osquery-does-with-your-table)
- [Running a command](#running-a-command)
- [Reading files users control](#reading-files-users-control)
- [Covering every user](#covering-every-user)
- [Constraints](#constraints)
- [Joins, caching, and concurrency](#joins-caching-and-concurrency)
- [Errors and logging](#errors-and-logging)
- [Platform notes](#platform-notes)
- [Helpers in fleetd](#helpers-in-fleetd)

## What osquery does with your table

Checked against osqueryd 5.24:

| You do this | osquery does this |
|---|---|
| Return `"9999999999"` in an `INTEGER` column | Reports `1410065407`. Use `BigIntColumn` |
| Return `""` or `"abc"` in a numeric column | Reports an empty value, no error |
| Leave out a declared column | Reports an empty value |
| Return a key that isn't a declared column | Drops it silently, so a typo looks like missing data |
| Return an error | Fails the whole query: `error generating table: …` |
| Panic | The process dies: `Extension call failed: No more data to read`. In fleetd, that's orbit itself |
| Use a name that's taken | Rejects your whole extension, not only that table |
| `table.RequiredColumn()` and a query without that `WHERE` | Fails the query |

Every value is a string, including numbers and booleans (`"1"` / `"0"`).

## Running a command

`runTool` in the template is the pattern: fixed paths, deadline, `WaitDelay`, capped output, fixed environment. Inside fleetd, `tablehelpers.Exec` covers the simple case (paths and a timeout), but it doesn't cap output or set the environment.

- **Prefer a stable format.** Look for `--json`, `-plist`, or `-P` before you parse text meant for people. Set `LC_ALL=C`, or the output changes with the host's language.
- **Prefer an API or file over a command** when it's just as reliable: it's faster and has fewer ways to break.
- **Check a tool outside the system directories.** For `/usr/local`, `/opt`, or a vendor's folder, make sure only root can change the file and *every folder and symlink above it*: a root-owned binary in a user-writable folder can be swapped. `resolveTrusted` in `orbit/pkg/table/sshd_config/trusted_unix.go` does this.
- **Tools a user owns, like Homebrew**, have to run as that user:

  ```go
  cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: gid}}
  cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
  ```

  See `orbit/pkg/table/homebrew_outdated`. `brew` refuses to run as root anyway.
- **Arguments from a query** come from anyone who can run a live query. Allow only the characters you expect, reject a leading `-`, put `--` before them, and never build a shell string.

## Reading files users control

As root you can read everything, so a user who controls a path can make your table read something for them. Inside fleetd, use `orbit/pkg/table/internal/fsutil`: `OpenRegular(path)` and `ReadFileBounded(path)` refuse symlinks, FIFOs, and oversized files. In a standalone extension, on macOS and Linux:

```go
f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // NONBLOCK: a FIFO would hang here
if err != nil {
	return nil, err
}
defer f.Close()
fi, err := f.Stat() // check the open file, not the path, which can change in between
if err != nil {
	return nil, err
}
if !fi.Mode().IsRegular() || fi.Size() > maxBytes {
	return nil, fmt.Errorf("%s: not a regular file, or too large", path)
}
return io.ReadAll(io.LimitReader(f, maxBytes))
```

`O_NOFOLLOW` only covers the last part of the path. A parent folder can still be a symlink, so check that the file's owner is the user you expect too.

**SQLite databases**: copy the file *and* its `-wal` before you read. Without the `-wal` you miss recent changes, and opening the original can lock the app that's using it. The content is untrusted: `orbit/pkg/table/apple_accounts` runs `sqlite3` as the database's owner for that reason.

## Covering every user

`os.UserHomeDir()`, `~`, and `$HOME` give you root's home, or nothing, because a system service may not have `HOME` set. Inside fleetd, `homes.All()` in `orbit/pkg/table/internal/homes` returns every real user with their UID and folder. Report `uid` so people can `JOIN users USING (uid)`, and include `username`.

Settings that only exist in a user's session (macOS `defaults`, a Windows user's registry hive, the desktop keychain) can be missing or different when root asks. Test with the user logged in and logged out.

## Constraints

You can ignore the `WHERE` clause: osquery filters your rows again. Use it when it saves real work, or when the column is an input:

```go
func wanted(q table.QueryContext, column string) []string {
	var values []string
	for _, c := range q.Constraints[column].Constraints {
		if c.Operator == table.OperatorEquals {
			values = append(values, c.Expression)
		}
	}
	return values
}
```

- **Check the operator.** `!=`, `LIKE`, and `>` arrive the same way, and `LIMIT` shows up as a constraint too. Treating `path != 'x'` as `path = 'x'` returns wrong results. `tablehelpers.GetConstraints` ignores operators, so it's only safe for an input column where people always use `=`.
- **`IN (a, b)` and `OR` call you once per value**, each with one `=`.
- **Return the value back in the column.** If you were asked for `path = './x'` and return `path = '/a/x'`, osquery filters the row out.
- **Narrow, never widen.** If you aren't sure you can use a constraint, ignore it and return everything.

## Joins, caching, and concurrency

`users JOIN your_table USING (uid)` calls you once per user. With 130 local accounts, that was 130 `sshd` runs for one query until `fleetd_sshd_config` got a cache.

- Cache an expensive result for a few seconds. Long enough for one query, short enough that nobody sees old data.
- Calls can overlap, so guard shared state with a mutex. `singleflight` lets overlapping calls share one run. Check the cache again inside it.
- Return copies of cached rows if anything modifies them.
- Don't start work in `init()` or in the background. Work only when a query asks.
- Anything that uses the network is a problem: the query waits, it fails offline, and thousands of hosts ask at once. Avoid it, or cache for hours and say so in the docs.

## Errors and logging

- Wrap errors with what you were doing. For a loop over users, decide: fail the query, or return the good rows and mark the bad one with a `status` or `error` column. Skipping one silently is the thing to avoid.
- Policies: a failed query gives **no result**, not a fail. That's right for "can't tell", but conditional access treats no result as compliant, so mention it in the table's notes.
- Error text reaches the Fleet server. Cap it, and don't echo file contents or raw query input.
- `Exec`-style wrappers put `fs.ErrNotExist` in the error for a missing binary. Make sure "the *database* is missing" and "the *tool that reads it* is missing" don't end up in the same branch.
- fleetd uses zerolog: `log.Debug().Err(err).Str("path", p).Msg("…")`. Use debug for expected things. A table that logs at info on every query floods the log.

## Platform notes

**macOS**
- Reading another app's data, `~/Library/Mail`, `TCC.db`, and similar needs Full Disk Access, even as root. Orbit has it only if an MDM profile grants it. Return an error that says so.
- Undocumented databases and command output change between releases. Check the beta if there is one.

**Linux**
- Distributions put binaries in different places, and NixOS has no `/usr/bin` (it uses `/run/current-system/sw/bin`). List every path you support.
- Test one Debian-based and one Red Hat-based distribution. SELinux can block things on the second.

**Windows**
- It runs as SYSTEM: no `HKEY_CURRENT_USER` for the person at the keyboard. Loop over `HKEY_USERS`.
- Prefer the registry, `golang.org/x/sys/windows`, or WMI to PowerShell, which takes a second or more to start and can be blocked. If you need it, use the full path under `C:\Windows\System32\WindowsPowerShell\v1.0\`, with `-NoProfile -NonInteractive`.
- A 32-bit process sees a different registry and `System32`. Build for amd64 and arm64.

## Helpers in fleetd

Look here before writing your own (`orbit/pkg/table/…`):

| Need | Use |
|---|---|
| Run a command with a timeout | `tablehelpers.Exec` |
| Turn a command's JSON, plist, or XML into key/value rows without new code | `dataflattentable.TablePluginExec` |
| All users' homes | `internal/homes` |
| Read, hash, or walk user files safely | `internal/fsutil` |
| Check that only root can change a binary | `resolveTrusted` in `sshd_config` (copy it) |
| The logged-in user on a Mac | `tbl_common.GetConsoleUidGid` in `common` |

`internal/` packages can only be imported from inside `orbit/pkg/table`. In a standalone extension, copy what you need.
