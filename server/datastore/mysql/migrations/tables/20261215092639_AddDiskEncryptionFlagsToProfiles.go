package tables

import (
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/jmoiron/sqlx"
	"github.com/jmoiron/sqlx/reflectx"
)

func init() {
	MigrationClient.AddMigration("Add disk encryption flags to configuration profiles", Up_20261215092639)
}

// Var so tests can lower it to exercise the batching.
var profileBatchSize20261215092639 = 1000

// Up_20261215092639 flags custom disk encryption profiles so the conflict checks don't have to parse every profile of a
// fleet. It classifies with the same functions profile uploads use, so stored flags and upload validation agree. Fleet's
// own profiles (e.g. its FileVault profile) are never flagged, and a profile that can't be parsed is left unflagged.
// Uploads classify the profile with $FLEET_SECRET_* expanded, so the backfill does too.
func Up_20261215092639(tx *sql.Tx) error {
	// One ALTER per table adds all its columns, so checking one column covers both on retry.
	if !columnExists(tx, "mdm_apple_configuration_profiles", "has_filevault_payload") {
		if _, err := tx.Exec(`
ALTER TABLE mdm_apple_configuration_profiles
	ADD COLUMN has_filevault_payload TINYINT(1) NOT NULL DEFAULT 0,
	ADD COLUMN has_fde_recovery_key_escrow_payload TINYINT(1) NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("adding apple disk encryption flags: %w", err)
		}
	}
	if !columnExists(tx, "mdm_windows_configuration_profiles", "targets_bitlocker_csp") {
		if _, err := tx.Exec(`
ALTER TABLE mdm_windows_configuration_profiles
	ADD COLUMN targets_bitlocker_csp TINYINT(1) NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("adding windows disk encryption flag: %w", err)
		}
	}

	txx := &sqlx.Tx{Tx: tx, Mapper: reflectx.NewMapperFunc("db", sqlx.NameMapper)}
	secrets := &secretExpander20261215092639{tx: txx}

	if err := forEachCustomProfile20261215092639(txx,
		`SELECT profile_id AS id, name, mobileconfig AS content FROM mdm_apple_configuration_profiles WHERE profile_id > ? ORDER BY profile_id LIMIT ?`,
		func(id uint64, content []byte) error {
			content, err := secrets.expand(content)
			if err != nil {
				return err
			}
			diskEncryption, escrow, err := mobileconfig.Mobileconfig(content).DiskEncryptionPayloads()
			if err != nil || !diskEncryption {
				return nil //nolint:nilerr // unparseable profiles stay unflagged
			}
			_, err = tx.Exec(`UPDATE mdm_apple_configuration_profiles
				SET has_filevault_payload = 1, has_fde_recovery_key_escrow_payload = ? WHERE profile_id = ?`, escrow, id)
			return err
		}); err != nil {
		return fmt.Errorf("flagging apple profiles: %w", err)
	}

	if err := forEachCustomProfile20261215092639(txx,
		`SELECT auto_increment AS id, name, syncml AS content FROM mdm_windows_configuration_profiles WHERE auto_increment > ? ORDER BY auto_increment LIMIT ?`,
		func(id uint64, content []byte) error {
			content, err := secrets.expand(content)
			if err != nil {
				return err
			}
			if !fleet.SyncMLTargetsBitLockerCSP(content) {
				return nil
			}
			_, err = tx.Exec(`UPDATE mdm_windows_configuration_profiles SET targets_bitlocker_csp = 1 WHERE auto_increment = ?`, id)
			return err
		}); err != nil {
		return fmt.Errorf("flagging windows profiles: %w", err)
	}
	return nil
}

// secretExpander20261215092639 expands $FLEET_SECRET_* like the datastore's ExpandEmbeddedSecrets: values are XML-escaped
// only when the document starts with markup, so a secret holding the whole profile keeps its XML. Like the datastore, it only reads and decrypts the secrets a profile names, so an
// unrelated unreadable secret can't block the upgrade. A secret that's missing or can't be decrypted stays a placeholder.
type secretExpander20261215092639 struct {
	tx     *sqlx.Tx
	key    string
	values map[string]*string // looked-up names; nil value when missing or unreadable
}

func (e *secretExpander20261215092639) expand(content []byte) ([]byte, error) {
	names := fleet.ContainsPrefixVars(string(content), fleet.ServerSecretPrefix)
	if len(names) == 0 {
		return content, nil
	}
	for _, name := range names {
		if err := e.lookup(name); err != nil {
			return nil, err
		}
	}
	escape := strings.HasPrefix(strings.TrimSpace(string(content)), "<")
	return []byte(fleet.MaybeExpand(string(content), func(name string, _, _ int) (string, bool) {
		if !strings.HasPrefix(name, fleet.ServerSecretPrefix) {
			return "", false
		}
		val := e.values[strings.TrimPrefix(name, fleet.ServerSecretPrefix)]
		if val == nil {
			return "", false
		}
		if !escape {
			return *val, true
		}
		var b strings.Builder
		if err := xml.EscapeText(&b, []byte(*val)); err != nil {
			return "", false
		}
		return b.String(), true
	})), nil
}

func (e *secretExpander20261215092639) lookup(name string) error {
	if _, ok := e.values[name]; ok {
		return nil
	}
	if e.values == nil {
		key, err := migrationServerPrivateKey()
		if err != nil {
			return err
		}
		e.key, e.values = key, map[string]*string{}
	}
	e.values[name] = nil
	var encrypted []byte
	err := e.tx.Get(&encrypted, `SELECT value FROM secret_variables WHERE name = ?`, name)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("reading secret variable %q: %w", name, err)
	}
	value, err := decryptSecret20261215092639(encrypted, e.key)
	if err != nil {
		logger.Warn.Printf("Can't decrypt secret variable %q, classifying profiles that use it without it: %v", name, err)
		return nil
	}
	v := string(value)
	e.values[name] = &v
	return nil
}

// decryptSecret20261215092639 decrypts a secret_variables value. They're stored as AES-GCM nonce||ciphertext by the
// datastore's encrypt, without the version byte fleetcrypto.Decrypt expects.
func decryptSecret20261215092639(encrypted []byte, key string) ([]byte, error) {
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return nil, err
	}
	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(encrypted) < aesGCM.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ciphertext := encrypted[:aesGCM.NonceSize()], encrypted[aesGCM.NonceSize():]
	return aesGCM.Open(nil, nonce, ciphertext, nil)
}

type profile20261215092639 struct {
	ID      uint64 `db:"id"`
	Name    string `db:"name"`
	Content []byte `db:"content"`
}

// forEachCustomProfile20261215092639 calls fn for every profile Fleet doesn't own. selectStmt returns id, name and
// content for ids after its first argument, at most its second argument rows, ordered by id. It reads
// profileBatchSize20261215092639 rows at a time because profile contents can be large.
func forEachCustomProfile20261215092639(tx *sqlx.Tx, selectStmt string, fn func(id uint64, content []byte) error) error {
	reserved := mdm.FleetReservedProfileNames()
	var lastID uint64
	for {
		// Select reads the whole batch before fn's updates run: the transaction can't run statements while rows are open.
		var batch []profile20261215092639
		if err := tx.Select(&batch, selectStmt, lastID, profileBatchSize20261215092639); err != nil {
			return err
		}
		for _, p := range batch {
			lastID = p.ID
			if _, ok := reserved[p.Name]; ok {
				continue
			}
			if err := fn(p.ID, p.Content); err != nil {
				return err
			}
		}
		if len(batch) < profileBatchSize20261215092639 {
			return nil
		}
	}
}
