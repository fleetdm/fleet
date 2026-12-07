package fleet

import "time"

// CryptoHealthScan stores the results of a periodic certificate health scan.
type CryptoHealthScan struct {
	ID             uint      `json:"id" db:"id"`
	Grade          string    `json:"grade" db:"grade"`
	TotalHosts     int       `json:"total_hosts" db:"total_hosts"`
	TotalCerts     int       `json:"total_certs" db:"total_certs"`
	Expired        int       `json:"expired" db:"expired"`
	ExpiringSoon30 int       `json:"expiring_soon_30" db:"expiring_soon_30"`
	ExpiringSoon90 int       `json:"expiring_soon_90" db:"expiring_soon_90"`
	WeakAlgorithm  int       `json:"weak_algorithm" db:"weak_algorithm"`
	WeakKey        int       `json:"weak_key" db:"weak_key"`
	SelfSigned     int       `json:"self_signed" db:"self_signed"`
	CreatedAt      time.Time `json:"created_at" db:"created_at"`
}
