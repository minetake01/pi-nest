package tools

import "crypto/sha256"

func sha256Bytes(content []byte) [32]byte {
	return sha256.Sum256(content)
}
