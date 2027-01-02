//go:build unix

// Package apple_accounts implements the apple_accounts table, which reports the
// Apple Account (Apple ID / iCloud) each local user is signed in to on macOS.
package apple_accounts

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/osquery/osquery-go/plugin/table"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/singleflight"
)

// accountsDB is where accountsd keeps a user's Internet Accounts, relative to
// the home directory. Since macOS 27, ~/Library/Preferences/MobileMeAccounts.plist
// is an empty dictionary, so this Core Data store is the only place the
// signed-in Apple Account can still be read from.
const accountsDB = "Library/Accounts/Accounts4.sqlite"

// schemaCheckQuery returns 1 only if ZACCOUNT, ZACCOUNTTYPE, and
// ZACCOUNTPROPERTY are ordinary tables without virtual generated columns. The database is user-controlled,
// and a view, a virtual table, or a generated column would make
// appleAccountQuery run a query of the user's choosing. This reads only schema
// metadata, so it can't be subverted the same way. It runs as its own sqlite3
// process because SQLite still scans a virtual table when a guard in the same
// statement is false.
const schemaCheckQuery = `SELECT (SELECT count(*) FROM sqlite_schema WHERE type = 'table'
    AND name IN ('ZACCOUNT', 'ZACCOUNTTYPE', 'ZACCOUNTPROPERTY') AND sql LIKE 'CREATE TABLE %') = 3
  AND NOT EXISTS (SELECT 1 FROM pragma_table_xinfo('ZACCOUNT') WHERE hidden <> 0)
  AND NOT EXISTS (SELECT 1 FROM pragma_table_xinfo('ZACCOUNTTYPE') WHERE hidden <> 0)
  AND NOT EXISTS (SELECT 1 FROM pragma_table_xinfo('ZACCOUNTPROPERTY') WHERE hidden <> 0) AS ordinary;`

// appleAccountQuery selects the iCloud account rows. Other account types live
// in the same table: Google, Exchange, and Apple's own helper accounts
// (com.apple.account.AppleIDAuthentication, IdentityServices, ...), which
// repeat the Apple Account's username and would produce duplicate rows. It has
// no ORDER BY so that sqlite3 never sorts (or spills to temp files); the plan
// is a scan of ZACCOUNT in rowid order with a primary key lookup. The LIMIT
// lets Generate detect a crafted table with more rows than maxAccounts.
//
// A user can be signed in to more than one iCloud account: the one in System
// Settings and others added in Internet Accounts. The primaryAccount and
// isManagedAppleID properties tell them apart. Their values are archived
// plists, returned as hex so binary data survives the CSV output. Only BLOBs
// up to maxPropertyBytes are read: length() counts characters for TEXT, not
// bytes.
var appleAccountQuery = fmt.Sprintf(`SELECT a.ZUSERNAME AS apple_account, a.ZACTIVE AS active, a.ZAUTHENTICATED AS authenticated,
  (SELECT hex(p.ZVALUE) FROM ZACCOUNTPROPERTY p WHERE p.ZOWNER = a.Z_PK AND p.ZKEY = 'primaryAccount'
    AND typeof(p.ZVALUE) = 'blob' AND length(p.ZVALUE) <= %[2]d LIMIT 1) AS primary_account,
  (SELECT hex(p.ZVALUE) FROM ZACCOUNTPROPERTY p WHERE p.ZOWNER = a.Z_PK AND p.ZKEY = 'isManagedAppleID'
    AND typeof(p.ZVALUE) = 'blob' AND length(p.ZVALUE) <= %[2]d LIMIT 1) AS managed
FROM ZACCOUNT a JOIN ZACCOUNTTYPE t ON a.ZACCOUNTTYPE = t.Z_PK
WHERE t.ZIDENTIFIER = 'com.apple.account.AppleAccount' AND a.ZUSERNAME IS NOT NULL
LIMIT %[1]d;`, maxAccounts+1, maxPropertyBytes)

// signInOnlyQuery selects the Apple Accounts signed in without iCloud. macOS
// records an idms account for the sign-in itself, and an AppleAccount account
// with the same username only if iCloud is on. An idms account has no
// isManagedAppleID property, but a Managed Apple Account's names its
// organization. Unlike appleAccountQuery, its subquery can use a temporary
// index, which queryTimeout bounds.
var signInOnlyQuery = fmt.Sprintf(`SELECT a.ZUSERNAME AS apple_account, a.ZACTIVE AS active, a.ZAUTHENTICATED AS authenticated,
  (SELECT hex(p.ZVALUE) FROM ZACCOUNTPROPERTY p WHERE p.ZOWNER = a.Z_PK AND p.ZKEY = 'managedOrganizationName'
    AND typeof(p.ZVALUE) = 'blob' AND length(p.ZVALUE) <= %[2]d LIMIT 1) AS organization
FROM ZACCOUNT a JOIN ZACCOUNTTYPE t ON a.ZACCOUNTTYPE = t.Z_PK
WHERE t.ZIDENTIFIER = 'com.apple.account.idms' AND a.ZUSERNAME IS NOT NULL
  AND a.ZUSERNAME COLLATE NOCASE NOT IN (SELECT i.ZUSERNAME FROM ZACCOUNT i JOIN ZACCOUNTTYPE it ON i.ZACCOUNTTYPE = it.Z_PK
    WHERE it.ZIDENTIFIER = 'com.apple.account.AppleAccount' AND i.ZUSERNAME IS NOT NULL)
LIMIT %[1]d;`, maxAccounts+1, maxPropertyBytes)

const (
	queryTimeout     = 5 * time.Second
	snapshotAttempts = 3

	// A user normally has one Apple Account. The limits below bound what a
	// crafted database can make fleetd copy, buffer, and hand to osquery:
	// near-empty rows are a few bytes each, so the output cap alone would still
	// allow hundreds of thousands of them.
	maxAccounts      = 100
	maxPropertyBytes = 512
	maxFileBytes     = 64 << 20
	maxStderrBytes   = 4 << 10

	// maxStdoutBytes leaves room for every row, including the one past
	// maxAccounts, to carry both properties at their limit (two hex digits
	// per byte, plus a separator each) on top of the other columns' budget.
	maxStdoutBytes = 64<<10 + (maxAccounts+1)*2*(2*maxPropertyBytes+1)

	// osquery calls Generate once per joined row, back to back, for a query
	// that joins on this table. Reusing the user list that briefly lets those
	// calls share one directory lookup.
	usersCacheTTL = 5 * time.Second
)

// errNoDatabase means the user has no accounts database. It is kept distinct
// from fs.ErrNotExist so that a missing sqlite3 or temporary directory fails
// the query instead of looking like a user who isn't signed in.
var errNoDatabase = errors.New("no accounts database")

var (
	// Shelling out to the sqlite3 that ships with macOS avoids cgo and a
	// bundled SQLite. These are swapped out in tests.
	sqlite3Path  = "/usr/bin/sqlite3"
	listUsers    = localUsers
	readAccounts = readAppleAccounts

	// readTimeout bounds the user lookup and each user's read, including file
	// operations that can't be canceled, such as a stat or open that blocks on
	// a stalled network mount or on downloading a cloud file. Swapped out in
	// tests.
	readTimeout = 15 * time.Second

	// flights lets concurrent queries share one user lookup and one read per
	// user, and keeps an operation stuck past readTimeout from being started
	// again while it's still stuck.
	flights singleflight.Group

	usersCache struct {
		sync.Mutex
		users   []localUser
		expires time.Time
	}
)

// localUser is an account whose home directory may hold an accounts database.
type localUser struct {
	UID      string
	GID      string
	Username string
	HomeDir  string
}

// appleAccount is one Apple Account row from a user's accounts database.
type appleAccount struct {
	AppleAccount  string
	Active        string
	Authenticated string
	IsPrimary     string
	IsManaged     string
}

// Columns is the schema of the table.
func Columns() []table.ColumnDefinition {
	return []table.ColumnDefinition{
		table.BigIntColumn("uid"),
		table.TextColumn("username"),
		table.TextColumn("apple_account"),
		table.IntegerColumn("active"),
		table.IntegerColumn("authenticated"),
		table.IntegerColumn("is_primary"),
		table.IntegerColumn("is_managed"),
		table.IntegerColumn("icloud"),
		table.TextColumn("path"),
	}
}

// Generate is called to return the results for the table at query time.
func Generate(ctx context.Context, queryContext table.QueryContext) ([]map[string]string, error) {
	users, err := cachedUsers(ctx)
	if err != nil {
		return nil, err
	}
	icloud := wantsICloud(queryContext)
	results := []map[string]string{}
	for _, u := range users {
		if !matchesConstraints(u, queryContext) {
			continue
		}
		path := filepath.Join(u.HomeDir, accountsDB)
		accounts, err := readUser(ctx, u, icloud)
		if errors.Is(err, errNoDatabase) {
			// The user has never used anything backed by the Accounts
			// framework, so there is nobody signed in.
			continue
		}
		if err != nil {
			// Failing the query, rather than skipping the user, keeps a
			// database fleetd cannot read from looking like a user who is not
			// signed in, which a policy would count as a pass.
			if errors.Is(err, fs.ErrPermission) {
				return nil, fmt.Errorf("reading %s: %w (fleetd needs Full Disk Access)", path, err)
			}
			return nil, fmt.Errorf("reading %s: %w", path, err)
		}
		log.Debug().Str("path", path).Int("accounts", len(accounts)).Msg("apple_accounts: read accounts database")
		for _, a := range accounts {
			results = append(results, map[string]string{
				"uid":           u.UID,
				"username":      u.Username,
				"apple_account": a.AppleAccount,
				"active":        a.Active,
				"authenticated": a.Authenticated,
				"is_primary":    a.IsPrimary,
				"is_managed":    a.IsManaged,
				"icloud":        boolColumn(icloud),
				"path":          path,
			})
		}
	}
	return results, nil
}

// cachedUsers returns listUsers' result, reusing it for usersCacheTTL.
func cachedUsers(ctx context.Context) ([]localUser, error) {
	usersCache.Lock()
	users, fresh := usersCache.users, time.Now().Before(usersCache.expires)
	usersCache.Unlock()
	if fresh {
		return users, nil
	}
	v, err := shared(ctx, "users", func(ctx context.Context) (any, error) {
		users, err := listUsers(ctx)
		if err != nil {
			return nil, err
		}
		usersCache.Lock()
		usersCache.users, usersCache.expires = users, time.Now().Add(usersCacheTTL)
		usersCache.Unlock()
		return users, nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing users: %w", err)
	}
	users, _ = v.([]localUser)
	return users, nil
}

// shared runs fn once for all concurrent callers with the same key and waits
// for it for at most readTimeout. fn is detached from the caller's
// cancellation, so one canceled query can't fail it for the others.
func shared(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error) {
	ch := flights.DoChan(key, func() (any, error) { return fn(context.WithoutCancel(ctx)) })
	timer := time.NewTimer(readTimeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.Val, r.Err
	case <-timer.C:
		return nil, fmt.Errorf("timed out after %s", readTimeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// wantsICloud reports whether to return iCloud accounts, or, if the query asks
// for icloud = 0, the accounts signed in without iCloud. Those are left out by
// default because policies treat any row as an iCloud account.
func wantsICloud(queryContext table.QueryContext) bool {
	return !slices.ContainsFunc(queryContext.Constraints["icloud"].Constraints, func(c table.Constraint) bool {
		return c.Operator == table.OperatorEquals && c.Expression == "0"
	})
}

func boolColumn(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// matchesConstraints reports whether u can satisfy the query's equality
// constraints on uid and username. osquery calls Generate once per joined row
// (for example `users JOIN apple_accounts USING (uid)`) with that row's uid,
// and re-applies every constraint to the rows returned, so this only saves
// reading databases whose rows osquery would discard. Usernames are compared
// case-insensitively because osquery passes `= 'x' COLLATE NOCASE` as a plain
// equality.
func matchesConstraints(u localUser, queryContext table.QueryContext) bool {
	for _, c := range queryContext.Constraints["uid"].Constraints {
		if c.Operator != table.OperatorEquals {
			continue
		}
		if want, err := strconv.ParseInt(c.Expression, 10, 64); err == nil && strconv.FormatInt(want, 10) != u.UID {
			return false
		}
	}
	for _, c := range queryContext.Constraints["username"].Constraints {
		if c.Operator == table.OperatorEquals && !strings.EqualFold(c.Expression, u.Username) {
			return false
		}
	}
	return true
}

// readUser runs readAccounts for u, shared with concurrent queries and
// bounded by readTimeout.
func readUser(ctx context.Context, u localUser, icloud bool) ([]appleAccount, error) {
	v, err := shared(ctx, "read\x00"+boolColumn(icloud)+"\x00"+u.UID+"\x00"+u.HomeDir, func(ctx context.Context) (any, error) {
		return readAccounts(ctx, u, icloud)
	})
	accounts, _ := v.([]appleAccount)
	return accounts, err
}

// scanHomes lists the entries of dir (normally /Users) that may be home
// directories, named after the entry. Symlinks are included; resolveHomes
// keeps the ones that lead to a directory.
func scanHomes(dir string) ([]localUser, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		// A partial scan would silently leave users out.
		return nil, fmt.Errorf("listing %s: %w", dir, err)
	}
	var users []localUser
	for _, e := range entries {
		name := e.Name()
		if (e.IsDir() || e.Type()&fs.ModeSymlink != 0) && !strings.HasPrefix(name, ".") && name != "Shared" {
			users = append(users, localUser{Username: name, HomeDir: filepath.Join(dir, name)})
		}
	}
	return users, nil
}

// resolveHomes returns the candidates whose home directory exists, sorted by
// home directory. A candidate whose home is already listed is dropped, so
// earlier candidates win. Homes are compared by device and inode
// (os.SameFile) rather than by path: APFS is usually case-insensitive, and a
// home can be reached through a symlink. A missing UID or GID is filled in
// from the directory's owner.
func resolveHomes(candidates []localUser) ([]localUser, error) {
	var seen []os.FileInfo
	var users []localUser
	for _, u := range candidates {
		info, err := os.Stat(u.HomeDir)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			// No home directory, so no accounts database.
			continue
		}
		if err != nil {
			// Skipping a home that can't be checked would make its user
			// look signed out.
			return nil, fmt.Errorf("checking home directory %s: %w", u.HomeDir, err)
		}
		if !info.IsDir() || slices.ContainsFunc(seen, func(s os.FileInfo) bool { return os.SameFile(s, info) }) {
			continue
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil, fmt.Errorf("checking home directory %s: unexpected file info", u.HomeDir)
		}
		seen = append(seen, info)
		if u.UID == "" {
			u.UID = strconv.FormatUint(uint64(st.Uid), 10)
		}
		if u.GID == "" {
			u.GID = strconv.FormatUint(uint64(st.Gid), 10)
		}
		users = append(users, u)
	}
	// Stable ordering keeps query results comparable between runs.
	slices.SortFunc(users, func(a, b localUser) int { return strings.Compare(a.HomeDir, b.HomeDir) })
	return users, nil
}

// readAppleAccounts returns the iCloud accounts recorded in the accounts
// database under u's home directory, or, if icloud is false, the Apple
// Accounts signed in without iCloud. It returns errNoDatabase if there is no
// database.
func readAppleAccounts(ctx context.Context, u localUser, icloud bool) ([]appleAccount, error) {
	path, err := resolveInHome(u.HomeDir, filepath.Join(u.HomeDir, accountsDB))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoDatabase
	}
	if err != nil {
		return nil, err
	}
	uid, err := strconv.ParseUint(u.UID, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("invalid uid %q: %w", u.UID, err)
	}
	gid, err := strconv.ParseUint(u.GID, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("invalid gid %q: %w", u.GID, err)
	}
	owner := &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}

	snapshot, cleanup, err := snapshotDB(path, owner)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	records, err := runSQLite(ctx, snapshot, schemaCheckQuery, owner)
	if err != nil {
		return nil, err
	}
	if !slices.EqualFunc(records, [][]string{{"ordinary"}, {"1"}}, slices.Equal) {
		return nil, errors.New("ZACCOUNT and ZACCOUNTTYPE are not ordinary tables")
	}

	query := appleAccountQuery
	if !icloud {
		query = signInOnlyQuery
	}
	records, err = runSQLite(ctx, snapshot, query, owner)
	if err != nil {
		return nil, err
	}
	accounts := parseAccounts(records)
	if len(accounts) > maxAccounts {
		return nil, fmt.Errorf("more than %d Apple Accounts", maxAccounts)
	}
	return accounts, nil
}

// resolveInHome resolves symlinks in path and checks the result is still
// inside home. fleetd runs as root, so without this a user could link their
// database to another user's and be reported with that user's Apple Account.
func resolveInHome(home, path string) (string, error) {
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", err
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(realHome, realPath); err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("%s resolves to %s, outside the home directory", path, realPath)
	}
	return realPath, nil
}

// snapshotDB copies the database and its write-ahead log into a new private
// directory and returns the copy's path.
//
// accountsd keeps the database open in WAL mode, so a recent change such as a
// sign-in can sit in the -wal file until the next checkpoint. Querying a copy
// sees that change without taking locks on the live database or creating
// files next to it. The database and log are copied separately, so the copy
// is retried if either changed while it was being made.
//
// The copy is then handed to owner, whom sqlite3 runs as: the inner directory
// and its files become theirs, while the outer directory stays root's and only
// lets them traverse it, so they can't rename or replace the inner one.
func snapshotDB(path string, owner *syscall.Credential) (string, func(), error) {
	outer, err := os.MkdirTemp("", "apple_accounts-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(outer) }
	fail := func(err error) (string, func(), error) {
		cleanup()
		return "", nil, err
	}
	inner := filepath.Join(outer, "db")
	if err := os.Mkdir(inner, 0o700); err != nil {
		return fail(err)
	}
	dst := filepath.Join(inner, filepath.Base(path))

	for attempt := 1; ; attempt++ {
		before := fileStates(path, path+"-wal")
		copied, err := copyOwnedFile(path, dst, owner.Uid)
		if err != nil {
			return fail(err)
		}
		if !copied {
			return fail(errNoDatabase)
		}
		copied, err = copyOwnedFile(path+"-wal", dst+"-wal", owner.Uid)
		if err != nil {
			return fail(err)
		}
		if !copied {
			// Apple's sqlite3 can't open a WAL-mode database read-only without
			// a -wal file next to it. An empty one means the same as none.
			if err := os.WriteFile(dst+"-wal", nil, 0o600); err != nil {
				return fail(err)
			}
		}
		if fileStates(path, path+"-wal") == before {
			break
		}
		if attempt == snapshotAttempts {
			return fail(fmt.Errorf("%s kept changing while it was being copied", path))
		}
	}

	for _, p := range []string{dst, dst + "-wal", inner} {
		if err := os.Lchown(p, int(owner.Uid), int(owner.Gid)); err != nil {
			return fail(err)
		}
	}
	if err := os.Chmod(outer, 0o711); err != nil { //nolint:gosec // traverse-only, so sqlite3 can reach the inner directory
		return fail(err)
	}
	return dst, cleanup, nil
}

// fileStates summarizes the identity, size, and modification time of each
// path, for detecting a write between two points in time. A missing file is
// recorded as such, so a -wal file appearing or disappearing also counts.
func fileStates(paths ...string) string {
	var b strings.Builder
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			b.WriteString("-;")
			continue
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			b.WriteString("-;")
			continue
		}
		fmt.Fprintf(&b, "%d/%d/%d/%d;", st.Dev, st.Ino, info.Size(), info.ModTime().UnixNano())
	}
	return b.String()
}

// copyOwnedFile copies src to dst if src is a regular file owned by uid and
// no larger than maxFileBytes. It returns false, and no error, if src doesn't
// exist.
//
// The checks run on the opened file rather than the path, so a path component
// swapped for a symlink after resolveInHome (or a -wal symlink, which it never
// sees) leads to a file the user doesn't own and is rejected. noFollowFlags
// refuses to follow symlinks while opening, and O_NONBLOCK keeps a FIFO from
// blocking the open.
func copyOwnedFile(src, dst string, uid uint32) (bool, error) {
	in, err := os.OpenFile(src, os.O_RDONLY|noFollowFlags|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", src)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != uid {
		return false, fmt.Errorf("%s is not owned by uid %d", src, uid)
	}
	if info.Size() > maxFileBytes {
		return false, fmt.Errorf("%s is larger than %d bytes", src, maxFileBytes)
	}

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return false, err
	}
	n, err := io.Copy(out, io.LimitReader(in, maxFileBytes+1))
	if err == nil && n > maxFileBytes {
		err = fmt.Errorf("%s is larger than %d bytes", src, maxFileBytes)
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err == nil, err
}

// runSQLite runs query against the database at path and returns sqlite3's CSV
// output as records, starting with the header row when there are any rows.
// When fleetd runs as root, sqlite3 runs as owner, so a flaw in SQLite's
// handling of a crafted file gains the user nothing they don't already have.
func runSQLite(ctx context.Context, path, query string, owner *syscall.Credential) ([][]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	// -safe and -readonly keep even a query the user controls from writing
	// files, attaching databases, or loading extensions. -init /dev/null skips
	// ~/.sqliterc, which could change the output mode.
	cmd := exec.CommandContext(ctx, sqlite3Path,
		"-init", "/dev/null", "-safe", "-readonly", "-batch", "-bail", "-csv", "-header",
		path, query)
	if os.Geteuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: owner}
	}
	stdout := &limitedBuffer{max: maxStdoutBytes}
	stderr := &limitedBuffer{max: maxStderrBytes}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	switch {
	case stdout.exceeded:
		return nil, fmt.Errorf("sqlite3 output exceeded %d bytes", maxStdoutBytes)
	case ctx.Err() != nil:
		return nil, fmt.Errorf("sqlite3: %w", ctx.Err())
	case err != nil:
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("sqlite3: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("sqlite3: %w", err)
	}

	records, err := csv.NewReader(bytes.NewReader(stdout.Bytes())).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parsing sqlite3 output: %w", err)
	}
	return records, nil
}

var errOutputLimit = errors.New("output limit exceeded")

// limitedBuffer keeps the first max bytes written to it. A write past that
// fails, which closes the pipe and stops sqlite3 at its next write instead of
// letting it stream output until the timeout. The bytes.Buffer is a named
// field, not embedded, so io.Copy can't bypass Write through its ReadFrom.
type limitedBuffer struct {
	buf      bytes.Buffer
	max      int
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); len(p) > room {
		b.exceeded = true
		b.buf.Write(p[:room])
		return room, errOutputLimit
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *limitedBuffer) String() string { return b.buf.String() }

// parseAccounts maps the records of appleAccountQuery or signInOnlyQuery,
// which start with a header row unless the query matched nothing, to accounts.
func parseAccounts(records [][]string) []appleAccount {
	if len(records) == 0 {
		return nil
	}

	column := map[string]int{}
	for i, name := range records[0] {
		column[name] = i
	}
	field := func(record []string, name string) string {
		if i, ok := column[name]; ok && i < len(record) {
			return record[i]
		}
		return ""
	}

	accounts := make([]appleAccount, 0, len(records)-1)
	for _, record := range records[1:] {
		managed := boolProperty(field(record, "managed"))
		if isNonEmptyStringProperty(field(record, "organization")) {
			managed = "1"
		}
		accounts = append(accounts, appleAccount{
			AppleAccount:  field(record, "apple_account"),
			Active:        field(record, "active"),
			Authenticated: field(record, "authenticated"),
			IsPrimary:     boolProperty(field(record, "primary_account")),
			IsManaged:     managed,
		})
	}
	return accounts
}

// boolProperty decodes a hex-encoded account property holding a boolean. It
// returns "1" or "0", or "" if the property is missing or isn't a boolean, so
// a policy checking for 1 fails rather than guessing.
func boolProperty(hexValue string) string {
	bp, obj, ok := propertyValue(hexValue)
	if !ok {
		return ""
	}
	switch marker, _ := bp.marker(obj); marker {
	case 0x09:
		return "1"
	case 0x08:
		return "0"
	default:
		return ""
	}
}

// isNonEmptyStringProperty reports whether a hex-encoded account property
// holds a string other than "", in either of a binary plist's encodings
// (ASCII or UTF-16).
func isNonEmptyStringProperty(hexValue string) bool {
	bp, obj, ok := propertyValue(hexValue)
	if !ok {
		return false
	}
	for _, kind := range []byte{0x5, 0x6} {
		if count, _, ok := bp.container(obj, kind); ok && count > 0 {
			return true
		}
	}
	return false
}

// propertyValue finds the value of a hex-encoded account property, either
// archived with NSKeyedArchiver (as accountsd stores it) or as a plain binary
// plist. It returns the plist and the index of the value's object.
//
// The value comes from a user-controlled database and fleetd runs as root, so
// rather than a general plist decoder, which expands shared references and
// can turn a few hundred bytes into hundreds of megabytes, this follows only
// the handful of references that lead to the value.
func propertyValue(hexValue string) (bp binaryPlist, obj uint64, ok bool) {
	data, err := hex.DecodeString(hexValue)
	if err != nil {
		return binaryPlist{}, 0, false
	}
	bp, ok = parseBinaryPlist(data)
	if !ok {
		return binaryPlist{}, 0, false
	}
	if marker, ok := bp.marker(bp.top); !ok || marker>>4 != 0xD {
		return bp, bp.top, ok
	}
	top, ok := bp.dictValue(bp.top, "$top")
	if !ok {
		return binaryPlist{}, 0, false
	}
	rootRef, ok := bp.dictValue(top, "root")
	if !ok {
		return binaryPlist{}, 0, false
	}
	root, ok := bp.uid(rootRef)
	if !ok {
		return binaryPlist{}, 0, false
	}
	objects, ok := bp.dictValue(bp.top, "$objects")
	if !ok {
		return binaryPlist{}, 0, false
	}
	obj, ok = bp.arrayElement(objects, root)
	// An archived nil is a reference to the first object, the string "$null".
	return bp, obj, ok && root != 0
}

// binaryPlist gives bounds-checked access to the objects of a binary plist
// ("bplist00") by index, without decoding the whole object graph.
type binaryPlist struct {
	data       []byte
	offsets    []byte // the offset table
	offsetSize uint64
	refSize    uint64
	numObjects uint64
	top        uint64
}

// ulen returns len(b) as a uint64, for offset arithmetic.
func ulen(b []byte) uint64 {
	return uint64(len(b)) //nolint:gosec // a length is never negative
}

func parseBinaryPlist(data []byte) (binaryPlist, bool) {
	const headerLen, trailerLen = 8, 32
	if len(data) < headerLen+trailerLen || string(data[:headerLen]) != "bplist00" {
		return binaryPlist{}, false
	}
	trailer := data[len(data)-trailerLen:]
	bp := binaryPlist{
		data:       data,
		offsetSize: uint64(trailer[6]),
		refSize:    uint64(trailer[7]),
		numObjects: binary.BigEndian.Uint64(trailer[8:16]),
		top:        binary.BigEndian.Uint64(trailer[16:24]),
	}
	tableStart := binary.BigEndian.Uint64(trailer[24:32])
	tableEnd := ulen(data) - trailerLen
	if bp.offsetSize < 1 || bp.offsetSize > 8 || bp.refSize < 1 || bp.refSize > 8 ||
		bp.top >= bp.numObjects || tableStart < headerLen || tableStart > tableEnd ||
		bp.numObjects > (tableEnd-tableStart)/bp.offsetSize {
		return binaryPlist{}, false
	}
	bp.offsets = data[tableStart:tableEnd]
	bp.data = data[:tableStart]
	return bp, true
}

// readUint reads a big-endian unsigned integer of size bytes at pos in b.
func readUint(b []byte, pos, size uint64) (uint64, bool) {
	if size > 8 || pos > ulen(b) || size > ulen(b)-pos {
		return 0, false
	}
	var v uint64
	for _, c := range b[pos : pos+size] {
		v = v<<8 | uint64(c)
	}
	return v, true
}

// offset returns where object i starts.
func (bp binaryPlist) offset(i uint64) (uint64, bool) {
	if i >= bp.numObjects {
		return 0, false
	}
	off, ok := readUint(bp.offsets, i*bp.offsetSize, bp.offsetSize)
	if !ok || off < 8 || off >= ulen(bp.data) {
		return 0, false
	}
	return off, true
}

func (bp binaryPlist) marker(i uint64) (byte, bool) {
	off, ok := bp.offset(i)
	if !ok {
		return 0, false
	}
	return bp.data[off], true
}

// container returns the element count of the array, dict, or ASCII string at
// i, and where its contents start.
func (bp binaryPlist) container(i uint64, kind byte) (count, start uint64, ok bool) {
	off, ok := bp.offset(i)
	if !ok || bp.data[off]>>4 != kind {
		return 0, 0, false
	}
	count, start = uint64(bp.data[off]&0x0F), off+1
	if count == 0x0F {
		// The count follows as an integer object: 0x1n, then 2^n bytes.
		if start >= ulen(bp.data) || bp.data[start]>>4 != 0x1 || bp.data[start]&0x0F > 3 {
			return 0, 0, false
		}
		size := uint64(1) << (bp.data[start] & 0x0F)
		if count, ok = readUint(bp.data, start+1, size); !ok {
			return 0, 0, false
		}
		start += 1 + size
	}
	return count, start, true
}

// ref returns the n-th object reference stored from start.
func (bp binaryPlist) ref(start, n uint64) (uint64, bool) {
	if n > ulen(bp.data)/bp.refSize {
		return 0, false
	}
	return readUint(bp.data, start+n*bp.refSize, bp.refSize)
}

func (bp binaryPlist) arrayElement(i, n uint64) (uint64, bool) {
	count, start, ok := bp.container(i, 0xA)
	if !ok || n >= count {
		return 0, false
	}
	return bp.ref(start, n)
}

// dictValue returns the value of the dict at i whose key is the ASCII string
// key. A dict stores all its key references, then all its value references.
func (bp binaryPlist) dictValue(i uint64, key string) (uint64, bool) {
	count, start, ok := bp.container(i, 0xD)
	if !ok || count > bp.numObjects {
		return 0, false
	}
	for n := range count {
		k, ok := bp.ref(start, n)
		if !ok {
			return 0, false
		}
		if length, kstart, ok := bp.container(k, 0x5); ok && length == uint64(len(key)) &&
			kstart+length <= ulen(bp.data) && string(bp.data[kstart:kstart+length]) == key {
			return bp.ref(start, count+n)
		}
	}
	return 0, false
}

// uid returns the value of the UID object at i.
func (bp binaryPlist) uid(i uint64) (uint64, bool) {
	off, ok := bp.offset(i)
	if !ok || bp.data[off]>>4 != 0x8 || bp.data[off]&0x0F > 7 {
		return 0, false
	}
	return readUint(bp.data, off+1, uint64(bp.data[off]&0x0F)+1)
}
