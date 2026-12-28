package trust

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// CodeCount is how many backup codes a set has.
const CodeCount = 10

const (
	saltBytes = 16
	// Without the letters that are read as digits: I, L, O and U.
	codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	codeLength   = 16
)

// NewCode returns 80 random bits as XXXX-XXXX-XXXX-XXXX.
func NewCode() string {
	raw := make([]byte, codeLength)
	_, _ = rand.Read(raw)
	var text strings.Builder
	for index, value := range raw {
		if index > 0 && index%4 == 0 {
			text.WriteByte('-')
		}
		text.WriteByte(codeAlphabet[value%32])
	}
	return text.String()
}

// normalizeCode forgives how a person writes a code down.
func normalizeCode(text string) (string, error) {
	code := strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1").Replace(strings.ToUpper(strings.TrimSpace(text)))
	if len(code) != codeLength || strings.Trim(code, codeAlphabet) != "" {
		return "", fmt.Errorf("コードは英数字 16 文字です")
	}
	return code, nil
}

// codeKey is slow on purpose: the public side of a code is no secret, so the
// only thing between it and the code is the price of a guess.
func codeKey(text string, salt []byte) (ed25519.PrivateKey, error) {
	code, err := normalizeCode(text)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(argon2.IDKey([]byte(code), salt, 3, 64*1024, 4, ed25519.SeedSize)), nil
}

func codeTeam(hub, founder string) string { return hub + "\n" + founder }

// NewCodes returns codes to show once, and the set that goes into the log.
func NewCodes(hub, founder string) ([]string, CodeSet, error) {
	set := CodeSet{Salt: make([]byte, saltBytes)}
	_, _ = rand.Read(set.Salt)
	codes := make([]string, CodeCount)
	for index := range codes {
		codes[index] = NewCode()
		key, err := codeKey(codes[index], set.Salt)
		if err != nil {
			return nil, set, err
		}
		set.Codes = append(set.Codes, Code{
			Key: hex.EncodeToString(key.Public().(ed25519.PublicKey)), Signature: ed25519.Sign(key, message(codePurpose, codeTeam(hub, founder))),
		})
	}
	return codes, set, nil
}

// Recovery is a backup code in use.
type Recovery struct{ key ed25519.PrivateKey }

func NewRecovery(code string, salt []byte) (*Recovery, error) {
	key, err := codeKey(code, salt)
	return &Recovery{key: key}, err
}

func (r *Recovery) ID() string { return hex.EncodeToString(r.key.Public().(ed25519.PublicKey)) }

// RecoveryRequest asks for the device log on the strength of a code.
type RecoveryRequest struct {
	Hub string `json:"hub"`
	GUI string `json:"gui"`
}

const requestPurpose = "recovery-request"

func (r *Recovery) SignRequest(hub, gui string) (Signed, error) {
	return sign(r.key, requestPurpose, RecoveryRequest{Hub: hub, GUI: gui})
}

func (s Signed) OpenRequest() (request RecoveryRequest, err error) {
	err = s.Open(requestPurpose, &request)
	return request, err
}

// SignAdd registers a GUI by the code, but only at the Hub the code was made
// for. The registry has checked what the code signed.
func (r *Recovery) SignAdd(registry *Registry, hub string, device Device) (Signed, error) {
	if !registry.HasUnusedCode(r.ID()) {
		return Signed{}, fmt.Errorf("このバックアップコードは使えません")
	}
	if registry.hub != hub {
		return Signed{}, ErrOtherPeer
	}
	e := registry.next()
	e.Add = &device
	return sign(r.key, entryPurpose, e)
}

// SetupProof shows knowledge of the code a new Hub prints, without revealing
// it. It names both keys of the connection, so nobody in between can pass it on.
func SetupProof(code, side, hub, gui string) ([]byte, error) {
	normal, err := normalizeCode(code)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, []byte(normal))
	fmt.Fprintf(mac, "pinest/v1/setup\n%s\n%s\n%s", side, hub, gui)
	return mac.Sum(nil), nil
}

func SameProof(a, b []byte) bool { return hmac.Equal(a, b) }

// PairingNonce is what each side of a pairing contributes to the number.
func PairingNonce() []byte {
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce)
	return nonce
}

func hashParts(parts ...string) []byte {
	digest := sha256.New()
	for _, part := range parts {
		_ = binary.Write(digest, binary.BigEndian, uint64(len(part)))
		digest.Write([]byte(part))
	}
	return digest.Sum(nil)
}

func (d Device) parts() []string { return []string{d.Key, d.Role, d.Name, d.SealKey, d.With} }

// PairingCommitment fixes the new device and its nonce before the GUI answers.
func PairingCommitment(device Device, nonce []byte) []byte {
	return hashParts(append([]string{"pinest/v1/pair-commit", string(nonce)}, device.parts()...)...)
}

// PairingNumber is what a person compares on both screens. Because each side
// commits before it learns the other's nonce, someone in between has one guess
// in a million, not as many as they can compute.
func PairingNumber(device Device, hub, genesis string, deviceNonce, guiNonce []byte) string {
	digest := hashParts(append([]string{"pinest/v1/pair-number", hub, genesis, string(deviceNonce), string(guiNonce)}, device.parts()...)...)
	number := binary.BigEndian.Uint64(digest) % 1_000_000
	return fmt.Sprintf("%03d %03d", number/1000, number%1000)
}
