package envelope

import (
	"bytes"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	// KeyIDSize is the length of a key ID in bytes.
	KeyIDSize = 8
	// PublicKeySize is the length of a serialized public key in bytes:
	// the ML-KEM-1024 encapsulation key (1568) then the uncompressed P-384 point (97).
	PublicKeySize = 1568 + 97
	// PrivateKeySize is the length of a serialized private key in bytes: the
	// 32-byte seed that SerializePrivateKey outputs for MLKEM1024-P384.
	PrivateKeySize = 32
)

// KeyID identifies a v2 key pair. It is the first 8 bytes of the SHA-256 of the
// serialized public key.
type KeyID [KeyIDSize]byte

// String returns the key ID as 16 lowercase hex characters.
func (id KeyID) String() string {
	return hex.EncodeToString(id[:])
}

func keyIDOf(publicKey []byte) KeyID {
	sum := sha256.Sum256(publicKey)
	var id KeyID
	copy(id[:], sum[:KeyIDSize])
	return id
}

// PublicKey is a v2 encryption key. It is safe for concurrent use.
type PublicKey struct {
	pk  hpke.PublicKey
	raw []byte
	id  KeyID
}

// ParsePublicKey parses a serialized public key (PublicKeySize bytes).
func ParsePublicKey(b []byte) (*PublicKey, error) {
	if len(b) != PublicKeySize {
		return nil, fmt.Errorf("%w: public key must be %d bytes, got %d", ErrInvalidKey, PublicKeySize, len(b))
	}
	pk, err := kem.NewPublicKey(b)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	raw := bytes.Clone(b)
	return &PublicKey{pk: pk, raw: raw, id: keyIDOf(raw)}, nil
}

// PublicKeyFromBase64 parses a public key in standard, padded base64.
func PublicKeyFromBase64(s string) (*PublicKey, error) {
	b, err := decodeBase64(s)
	if err != nil {
		return nil, err
	}
	return ParsePublicKey(b)
}

// Bytes returns a copy of the serialized public key.
func (k *PublicKey) Bytes() []byte {
	return bytes.Clone(k.raw)
}

// Base64 returns the serialized public key in standard, padded base64.
func (k *PublicKey) Base64() string {
	return base64.StdEncoding.EncodeToString(k.raw)
}

// KeyID returns the key ID that envelopes for this key carry.
func (k *PublicKey) KeyID() KeyID {
	return k.id
}

// PrivateKey is a v2 decryption key. It is safe for concurrent use.
// fmt prints only its key ID (or a pointer address for a copied value), never the secret.
type PrivateKey struct {
	// s keeps the secret behind a pointer, so fmt never walks into it.
	s *privateKeyState
}

type privateKeyState struct {
	sk   hpke.PrivateKey
	seed []byte
	pub  *PublicKey
}

// GenerateKey generates a new v2 key pair from crypto/rand.
func GenerateKey() (*PrivateKey, error) {
	sk, err := kem.GenerateKey()
	if err != nil {
		return nil, err
	}
	seed, err := sk.Bytes()
	if err != nil {
		return nil, err
	}
	return ParsePrivateKey(seed)
}

// ParsePrivateKey parses a serialized private key: the PrivateKeySize-byte seed.
func ParsePrivateKey(seed []byte) (*PrivateKey, error) {
	if len(seed) != PrivateKeySize {
		return nil, fmt.Errorf("%w: private key must be %d bytes, got %d", ErrInvalidKey, PrivateKeySize, len(seed))
	}
	sk, err := kem.NewPrivateKey(seed)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	raw := sk.PublicKey().Bytes()
	return &PrivateKey{s: &privateKeyState{
		sk:   sk,
		seed: bytes.Clone(seed),
		pub:  &PublicKey{pk: sk.PublicKey(), raw: raw, id: keyIDOf(raw)},
	}}, nil
}

// PrivateKeyFromBase64 parses a private key in standard, padded base64.
func PrivateKeyFromBase64(s string) (*PrivateKey, error) {
	b, err := decodeBase64(s)
	if err != nil {
		return nil, err
	}
	return ParsePrivateKey(b)
}

// Bytes returns a copy of the serialized private key. It is secret.
func (k *PrivateKey) Bytes() []byte {
	return bytes.Clone(k.s.seed)
}

// Base64 returns the serialized private key in standard, padded base64. It is secret.
func (k *PrivateKey) Base64() string {
	return base64.StdEncoding.EncodeToString(k.s.seed)
}

// PublicKey returns the matching public key.
func (k *PrivateKey) PublicKey() *PublicKey {
	return k.s.pub
}

// KeyID returns the key ID of the key pair.
func (k *PrivateKey) KeyID() KeyID {
	return k.s.pub.id
}

// String prints the key ID only, so a logged key does not leak the secret.
func (k *PrivateKey) String() string {
	if !k.valid() {
		return "envelope.PrivateKey(invalid)"
	}
	return "envelope.PrivateKey(" + k.s.pub.id.String() + ")"
}

// GoString prints the key ID only, so %#v does not leak the secret.
func (k *PrivateKey) GoString() string {
	return k.String()
}

func (k *PrivateKey) valid() bool {
	return k != nil && k.s != nil && k.s.sk != nil && k.s.pub != nil
}

// decodeBase64 decodes standard, padded base64 strictly: no line breaks and
// no non-zero padding bits, so each byte string has exactly one text form.
func decodeBase64(s string) ([]byte, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, ErrInvalidEncoding
	}
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, ErrInvalidEncoding
	}
	return b, nil
}
