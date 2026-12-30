package main

import (
	"crypto/sha256"
	"fmt"
	randv2 "math/rand/v2"

	"github.com/google/uuid"
)

// hostSeed derives a host's identity (UUID, serial, hostname, MDM device IDs) and its
// once-per-host choices from the container's --seed and the host's index, so a container
// restarted with the same seed comes back as the same hosts instead of enrolling new ones.
// Each value has its own stream, so changing one flag between runs doesn't reshuffle the rest.
type hostSeed struct {
	seed  int64
	index int
}

// source keys a generator with the whole hash: math/rand's sources keep only 31 bits of a
// seed, so the hosts of a large fleet would share streams, and with them UUIDs.
func (h hostSeed) source(purpose string) *randv2.ChaCha8 {
	return randv2.NewChaCha8(sha256.Sum256(fmt.Appendf(nil, "%d/%d/%s", h.seed, h.index, purpose)))
}

func (h hostSeed) rng(purpose string) *randv2.Rand {
	return randv2.New(h.source(purpose)) //nolint:gosec // G404: load testing, not for crypto
}

func (h hostSeed) fraction(purpose string) float64 {
	return h.rng(purpose).Float64()
}

func (h hostSeed) uuid(purpose string) string {
	return uuid.Must(uuid.NewRandomFromReader(h.source(purpose))).String()
}

func (h hostSeed) str(purpose, charset string, n int) string {
	r := h.rng(purpose)
	b := make([]byte, n)
	for i := range b {
		b[i] = charset[r.IntN(len(charset))]
	}
	return string(b)
}

// Same alphabet as mdmtest's random serials.
const serialCharset = "0123456789ABCDEFGHJKMNPQRSTUVWXYZ"

// softwareVersionOption picks which version a host reports for software whose name starts
// with firstChar: 99% base (0), 0.9% alternate (1), 0.1% a patch version (2-31 => patch
// 0-29). Seed-derived, so a restarted host doesn't report new versions.
func softwareVersionOption(id hostSeed, firstChar rune) int {
	r := id.rng("software-version:" + string(firstChar))
	switch f := r.Float64(); {
	case f < 0.99:
		return 0
	case f < 0.999:
		return 1
	default:
		return 2 + r.IntN(30)
	}
}
