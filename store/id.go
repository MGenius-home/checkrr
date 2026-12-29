package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"time"
)

const crockfordBase32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewULID returns a 26-character lexicographically sortable Crockford Base32 ULID.
func NewULID(t time.Time) string {
	var b [16]byte
	ms := uint64(t.UTC().UnixMilli())
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	_, _ = rand.Read(b[6:])

	var out [26]byte
	// 10 chars for 48-bit timestamp (2 leading zero bits)
	out[0] = crockfordBase32[(b[0]&0xe0)>>5]
	out[1] = crockfordBase32[b[0]&0x1f]
	out[2] = crockfordBase32[(b[1]&0xf8)>>3]
	out[3] = crockfordBase32[((b[1]&0x07)<<2)|((b[2]&0xc0)>>6)]
	out[4] = crockfordBase32[(b[2]&0x3e)>>1]
	out[5] = crockfordBase32[((b[2]&0x01)<<4)|((b[3]&0xf0)>>4)]
	out[6] = crockfordBase32[((b[3]&0x0f)<<1)|((b[4]&0x80)>>7)]
	out[7] = crockfordBase32[(b[4]&0x7c)>>2]
	out[8] = crockfordBase32[((b[4]&0x03)<<3)|((b[5]&0xe0)>>5)]
	out[9] = crockfordBase32[b[5]&0x1f]

	// 16 chars for 80-bit randomness
	out[10] = crockfordBase32[(b[6]&0xf8)>>3]
	out[11] = crockfordBase32[((b[6]&0x07)<<2)|((b[7]&0xc0)>>6)]
	out[12] = crockfordBase32[(b[7]&0x3e)>>1]
	out[13] = crockfordBase32[((b[7]&0x01)<<4)|((b[8]&0xf0)>>4)]
	out[14] = crockfordBase32[((b[8]&0x0f)<<1)|((b[9]&0x80)>>7)]
	out[15] = crockfordBase32[(b[9]&0x7c)>>2]
	out[16] = crockfordBase32[((b[9]&0x03)<<3)|((b[10]&0xe0)>>5)]
	out[17] = crockfordBase32[b[10]&0x1f]
	out[18] = crockfordBase32[(b[11]&0xf8)>>3]
	out[19] = crockfordBase32[((b[11]&0x07)<<2)|((b[12]&0xc0)>>6)]
	out[20] = crockfordBase32[(b[12]&0x3e)>>1]
	out[21] = crockfordBase32[((b[12]&0x01)<<4)|((b[13]&0xf0)>>4)]
	out[22] = crockfordBase32[((b[13]&0x0f)<<1)|((b[14]&0x80)>>7)]
	out[23] = crockfordBase32[(b[14]&0x7c)>>2]
	out[24] = crockfordBase32[((b[14]&0x03)<<3)|((b[15]&0xe0)>>5)]
	out[25] = crockfordBase32[b[15]&0x1f]

	return string(out[:])
}

// FindingID returns a stable 16-hex-character identifier derived from the file path.
func FindingID(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:8])
}
