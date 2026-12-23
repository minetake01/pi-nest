// Package trust is what one PiNest device needs to know another: its own keys,
// the signed list of the devices that belong together, and the instructions a
// GUI signs for a node. Nothing in it relies on the Hub being honest.
package trust

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// Key is a device's identity. The signing key also authenticates its
// connections; what others seal for the device opens with the second one.
type Key struct {
	sign ed25519.PrivateKey
	seal *ecdh.PrivateKey
}

type keyFile struct {
	Sign []byte `json:"sign"`
	Seal []byte `json:"seal"`
}

func keyPath(dir string) string { return filepath.Join(dir, "device-key.json") }

// OpenKey reads the device's keys and creates them on first use. A damaged file
// is an error: silently becoming another device would lose its registration.
func OpenKey(dir string) (*Key, error) {
	raw, err := os.ReadFile(keyPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return ReplaceKey(dir)
	}
	if err != nil {
		return nil, fmt.Errorf("read device key: %w", err)
	}
	var file keyFile
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Sign) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s does not hold a device key", keyPath(dir))
	}
	seal, err := ecdh.X25519().NewPrivateKey(file.Seal)
	if err != nil {
		return nil, fmt.Errorf("%s does not hold a device key", keyPath(dir))
	}
	return &Key{sign: ed25519.NewKeyFromSeed(file.Sign), seal: seal}, nil
}

// ReplaceKey makes the device a new one; a revoked key can never return.
func ReplaceKey(dir string) (*Key, error) {
	key, err := NewKey()
	if err != nil {
		return nil, err
	}
	return key, key.Save(dir)
}

func NewKey() (*Key, error) {
	_, sign, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	seal, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Key{sign: sign, seal: seal}, nil
}

func (k *Key) Save(dir string) error {
	if err := WriteJSON(keyPath(dir), keyFile{Sign: k.sign.Seed(), Seal: k.seal.Bytes()}); err != nil {
		return fmt.Errorf("write device key: %w", err)
	}
	return nil
}

func (k *Key) ID() string { return hex.EncodeToString(k.sign.Public().(ed25519.PublicKey)) }

// SealID is the public key others seal for.
func (k *Key) SealID() string { return hex.EncodeToString(k.seal.PublicKey().Bytes()) }

// Signed is a statement and who made it. The payload travels as text, so its
// bytes are the same wherever the signature is checked.
type Signed struct {
	Signer    string `json:"signer"`
	Payload   string `json:"payload"`
	Signature []byte `json:"signature"`
}

// message keeps a signature made for one purpose from passing for another.
func message(purpose, payload string) []byte {
	return []byte("pinest/v1/" + purpose + "\n" + payload)
}

func sign(key ed25519.PrivateKey, purpose string, value any) (Signed, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return Signed{}, err
	}
	return Signed{
		Signer:  hex.EncodeToString(key.Public().(ed25519.PublicKey)),
		Payload: string(payload), Signature: ed25519.Sign(key, message(purpose, string(payload))),
	}, nil
}

func (k *Key) Sign(purpose string, value any) (Signed, error) { return sign(k.sign, purpose, value) }

func verify(signer, purpose, payload string, signature []byte) error {
	public, err := hex.DecodeString(signer)
	if err != nil || len(public) != ed25519.PublicKeySize {
		return fmt.Errorf("the signer is not a device key")
	}
	if !ed25519.Verify(public, message(purpose, payload), signature) {
		return fmt.Errorf("the signature is not valid")
	}
	return nil
}

// Open checks the signature before it reads the payload. Whether the signer may
// say this is for the caller to decide.
func (s Signed) Open(purpose string, value any) error {
	if err := verify(s.Signer, purpose, s.Payload, s.Signature); err != nil {
		return err
	}
	return json.Unmarshal([]byte(s.Payload), value)
}

func (s Signed) Digest() string {
	sum := sha256.Sum256([]byte(s.Signer + "\n" + s.Payload))
	return hex.EncodeToString(sum[:])
}

var sealInfo = []byte("pinest/v1/seal")

func seal(sealID string, data []byte) ([]byte, error) {
	raw, err := hex.DecodeString(sealID)
	if err != nil {
		return nil, err
	}
	public, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return nil, err
	}
	recipient, err := hpke.NewDHKEMPublicKey(public)
	if err != nil {
		return nil, err
	}
	return hpke.Seal(recipient, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), sealInfo, data)
}

func (k *Key) unseal(data []byte) ([]byte, error) {
	private, err := hpke.NewDHKEMPrivateKey(k.seal)
	if err != nil {
		return nil, err
	}
	return hpke.Open(private, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), sealInfo, data)
}

// certificate only carries the key: peers compare the key and nothing else.
func (k *Key) certificate() (tls.Certificate, error) {
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "PiNest"},
		NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, k.sign.Public(), k.sign)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k.sign}, err
}

// PeerKey is the key the other side of a connection proved to hold.
func PeerKey(state *tls.ConnectionState) (string, bool) {
	if state == nil || len(state.PeerCertificates) == 0 {
		return "", false
	}
	public, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	return hex.EncodeToString(public), ok
}

// ServerTLS lets anyone connect; who they are is decided per request, because a
// device that is not registered yet has to be able to ask.
func (k *Key) ServerTLS() (*tls.Config, error) {
	certificate, err := k.certificate()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{certificate}, ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS13,
	}, nil
}

// ErrOtherHub means that whoever answered is not the Hub this device knows.
var ErrOtherHub = errors.New("接続先は、この機器が登録されている Hub ではありません")

// ClientTLS accepts only the given Hub.
func (k *Key) ClientTLS(hub string) (*tls.Config, error) {
	return k.clientTLS(func(key string) error {
		if key != hub {
			return ErrOtherHub
		}
		return nil
	})
}

// ProbeTLS accepts any Hub and tells its key, which nothing vouches for yet.
func (k *Key) ProbeTLS(seen func(hub string)) (*tls.Config, error) {
	return k.clientTLS(func(key string) error { seen(key); return nil })
}

func (k *Key) clientTLS(check func(string) error) (*tls.Config, error) {
	certificate, err := k.certificate()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS13,
		// No authority vouches for a Hub; its key is compared instead.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			key, ok := PeerKey(&state)
			if !ok {
				return ErrOtherHub
			}
			return check(key)
		},
	}, nil
}

// WriteJSON replaces a file at once, readable by its owner only.
func WriteJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file readable by its owner only.
	temp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}
