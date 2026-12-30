package mysql

import "github.com/fleetdm/fleet/v4/server/platform/crypto"

func encrypt(plainText []byte, key string) ([]byte, error) {
	return crypto.Encrypt(plainText, key)
}

// DecryptOrPassthrough decrypts data written by encrypt. Values stored before
// encryption was added are returned as-is. Unlock tokens are raw device bytes,
// so a legacy value can start with the version byte; failing hard on a decrypt
// error would make such a token unreadable.
func DecryptOrPassthrough(data []byte, key string) []byte {
	if len(key) == 0 || len(data) == 0 {
		return data
	}
	decrypted, err := crypto.Decrypt(data, key)
	if err != nil {
		return data
	}
	return decrypted
}
