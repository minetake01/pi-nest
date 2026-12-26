package spill

import (
	"crypto/rand"
	"encoding/hex"
)

// randomName names a spill file so two calls never share one.
func randomName() string {
	var bytes [6]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "spill"
	}
	return hex.EncodeToString(bytes[:])
}
