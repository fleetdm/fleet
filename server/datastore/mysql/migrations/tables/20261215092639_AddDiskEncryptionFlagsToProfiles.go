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
)

func init() {
	MigrationClient.AddMigration("Add disk encryption flags to configuration profiles", Up_20261215092639, Down_20261215092639)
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

	secrets := &secretExpander20261215092639{tx: tx}

	if err := forEachCustomProfile20261215092639(tx,
		`SELECT profile_id, name, mobileconfig FROM mdm_apple_configuration_profiles WHERE profile_id > ? ORDER BY profile_id LIMIT ?`,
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

	if err := forEachCustomProfile20261215092639(tx,
		`SELECT auto_increment, name, syncml FROM mdm_windows_configuration_profiles WHERE auto_increment > ? ORDER BY auto_increment LIMIT ?`,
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

// secretExpander20261215092639 expands $FLEET_SECRET_* like the datastore's ExpandEmbeddedSecrets, XML-escaping values,
// since both profile formats are XML. It loads the server private key and the secrets only once a profile needs them.
type secretExpander20261215092639 struct {
	tx     *sql.Tx
	values map[string]string // nil until loaded
}

func (e *secretExpander20261215092639) expand(content []byte) ([]byte, error) {
	if len(fleet.ContainsPrefixVars(string(content), fleet.ServerSecretPrefix)) == 0 {
		return content, nil
	}
	if e.values == nil {
		if err := e.load(); err != nil {
			return nil, err
		}
	}
	// A missing secret stays a placeholder, as the profile would fail to deliver anyway.
	return []byte(fleet.MaybeExpand(string(content), func(name string, _, _ int) (string, bool) {
		if !strings.HasPrefix(name, fleet.ServerSecretPrefix) {
			return "", false
		}
		val, ok := e.values[strings.TrimPrefix(name, fleet.ServerSecretPrefix)]
		if !ok {
			return "", false
		}
		var b strings.Builder
		if err := xml.EscapeText(&b, []byte(val)); err != nil {
			return "", false
		}
		return b.String(), true
	})), nil
}

func (e *secretExpander20261215092639) load() error {
	key, err := migrationServerPrivateKey()
	if err != nil {
		return err
	}
	rows, err := e.tx.Query(`SELECT name, value FROM secret_variables`)
	if err != nil {
		return fmt.Errorf("reading secret variables: %w", err)
	}
	defer rows.Close()
	e.values = map[string]string{}
	for rows.Next() {
		var name string
		var encrypted []byte
		if err := rows.Scan(&name, &encrypted); err != nil {
			return err
		}
		value, err := decryptSecret20261215092639(encrypted, key)
		if err != nil {
			return fmt.Errorf("decrypting secret variable %q: %w", name, err)
		}
		e.values[name] = string(value)
	}
	return rows.Err()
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
	id      uint64
	name    string
	content []byte
}

// forEachCustomProfile20261215092639 calls fn for every profile Fleet doesn't own. selectStmt returns (id, name, content)
// for ids after its first argument, at most its second argument rows, ordered by id. It reads
// profileBatchSize20261215092639 rows at a time because profile contents can be large.
func forEachCustomProfile20261215092639(tx *sql.Tx, selectStmt string, fn func(id uint64, content []byte) error) error {
	reserved := mdm.FleetReservedProfileNames()
	var lastID uint64
	for {
		batch, err := selectProfiles20261215092639(tx, selectStmt, lastID)
		if err != nil {
			return err
		}
		for _, p := range batch {
			lastID = p.id
			if _, ok := reserved[p.name]; ok {
				continue
			}
			if err := fn(p.id, p.content); err != nil {
				return err
			}
		}
		if len(batch) < profileBatchSize20261215092639 {
			return nil
		}
	}
}

func selectProfiles20261215092639(tx *sql.Tx, selectStmt string, afterID uint64) ([]profile20261215092639, error) {
	rows, err := tx.Query(selectStmt, afterID, profileBatchSize20261215092639)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batch []profile20261215092639
	for rows.Next() {
		var p profile20261215092639
		if err := rows.Scan(&p.id, &p.name, &p.content); err != nil {
			return nil, err
		}
		batch = append(batch, p)
	}
	return batch, rows.Err()
}

func Down_20261215092639(tx *sql.Tx) error {
	return nil
}
