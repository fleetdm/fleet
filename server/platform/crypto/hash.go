package crypto

import "crypto/sha256"

// HashToken returns the SHA-256 of a high-entropy random token, for storing and looking it up
// without keeping the token itself. Not for passwords or other guessable values. Migrations
// compute the same value in SQL with UNHEX(SHA2(token, 256)).
func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
