// Package digest names content by its SHA-256, in lowercase hex.
package digest

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
)

func Of(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

var pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Valid says whether text can be such a name.
func Valid(text string) bool { return pattern.MatchString(text) }
