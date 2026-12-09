// Package sessionmeta supplies identifiers recorded at session start.
package sessionmeta

import (
	"crypto/rand"
	"encoding/base32"
	"time"
)

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var entropyEncoding = base32.NewEncoding(crockford).WithPadding(base32.NoPadding)

// NewID returns a ULID with a 48-bit millisecond timestamp and 80 random bits.
func NewID(start time.Time) string {
	var id [26]byte
	ms := start.UnixMilli() & (1<<48 - 1)
	for i := 9; i >= 0; i-- {
		id[i] = crockford[ms&31]
		ms >>= 5
	}
	var entropy [10]byte
	rand.Read(entropy[:])
	entropyEncoding.Encode(id[10:], entropy[:])
	return string(id[:])
}
