package domain

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

func NewUUIDv7() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generate uuid: %w", err)
	}
	now := uint64(time.Now().UnixMilli())
	value[0] = byte(now >> 40)
	value[1] = byte(now >> 32)
	value[2] = byte(now >> 24)
	value[3] = byte(now >> 16)
	value[4] = byte(now >> 8)
	value[5] = byte(now)
	value[6] = (value[6] & 0x0f) | 0x70
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32], nil
}

// Now has a fixed width, so timestamps the Hub writes sort as text.
func Now() string { return Timestamp(time.Now()) }

func Timestamp(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05.000Z") }
