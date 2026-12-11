package envelope

import (
	"crypto/hpke"
	"encoding/base64"
)

const (
	// TagV1 is the first byte of every v1 (ECIES) ciphertext: the SEC1
	// uncompressed-point prefix of its ephemeral public key.
	TagV1 byte = 0x04
	// TagV2 is the first byte of every v2 envelope.
	TagV2 byte = 0x20

	// EncapsulatedKeySize is the length of the HPKE encapsulated key (enc) in
	// bytes: the ML-KEM-1024 ciphertext (1568) then the uncompressed P-384 point (97).
	EncapsulatedKeySize = 1568 + 97
	// Overhead is the number of bytes a v2 envelope adds to the plaintext:
	// version byte, key ID, enc and the 16-byte AES-GCM tag.
	Overhead = headerSize + EncapsulatedKeySize + aeadTagSize

	headerSize  = 1 + KeyIDSize
	aeadTagSize = 16

	infoLabel = "wego-card-envelope"
)

var (
	kem  = hpke.MLKEM1024P384()
	kdf  = hpke.HKDFSHA384()
	aead = hpke.AES256GCM()
)

// Version is a card-encryption envelope version.
type Version uint8

// Envelope versions that Detect reports.
const (
	VersionUnknown Version = iota
	VersionV1
	VersionV2
)

// String returns "v1", "v2" or "unknown".
func (v Version) String() string {
	switch v {
	case VersionV1:
		return "v1"
	case VersionV2:
		return "v2"
	default:
		return "unknown"
	}
}

// Detect reports the envelope version from the first byte of a raw (decoded)
// ciphertext. It does not validate the rest of the input; Decrypt does.
func Detect(ciphertext []byte) Version {
	if len(ciphertext) == 0 {
		return VersionUnknown
	}
	switch ciphertext[0] {
	case TagV1:
		return VersionV1
	case TagV2:
		return VersionV2
	default:
		return VersionUnknown
	}
}

// info returns the HPKE info input: the ASCII label, the version byte and the key ID.
func info(id KeyID) []byte {
	b := make([]byte, 0, len(infoLabel)+headerSize)
	b = append(b, infoLabel...)
	b = append(b, TagV2)
	return append(b, id[:]...)
}

// ParseKeyID returns the key ID of a v2 envelope without decrypting it, so a
// decryptor holding several keys can pick the right one.
func ParseKeyID(ciphertext []byte) (KeyID, error) {
	var id KeyID
	if len(ciphertext) == 0 {
		return id, ErrCiphertextTooShort
	}
	if ciphertext[0] != TagV2 {
		return id, ErrUnsupportedVersion
	}
	if len(ciphertext) < Overhead {
		return id, ErrCiphertextTooShort
	}
	copy(id[:], ciphertext[1:headerSize])
	return id, nil
}

// Encrypt seals plaintext to pub as a v2 envelope:
// TagV2 || key ID || enc || HPKE ciphertext.
func Encrypt(plaintext []byte, pub *PublicKey) ([]byte, error) {
	if pub == nil || pub.pk == nil {
		return nil, ErrInvalidKey
	}
	sealed, err := hpke.Seal(pub.pk, kdf, aead, info(pub.id), plaintext)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, headerSize+len(sealed))
	out = append(out, TagV2)
	out = append(out, pub.id[:]...)
	return append(out, sealed...), nil
}

// EncryptToBase64 encrypts like Encrypt and returns the envelope in standard, padded base64.
func EncryptToBase64(plaintext []byte, pub *PublicKey) (string, error) {
	ciphertext, err := Encrypt(plaintext, pub)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

// Decrypt opens a v2 envelope with priv. A v1 ciphertext returns
// ErrUnsupportedVersion; use Detect to route it to package ecies.
func Decrypt(ciphertext []byte, priv *PrivateKey) ([]byte, error) {
	if !priv.valid() {
		return nil, ErrInvalidKey
	}
	id, err := ParseKeyID(ciphertext)
	if err != nil {
		return nil, err
	}
	if id != priv.s.pub.id {
		return nil, ErrKeyIDMismatch
	}
	plaintext, err := hpke.Open(priv.s.sk, kdf, aead, info(id), ciphertext[headerSize:])
	if err != nil {
		return nil, ErrDecryptionFailed
	}
	return plaintext, nil
}

// DecryptBase64 decodes a standard, padded base64 envelope and decrypts it like Decrypt.
func DecryptBase64(ciphertext string, priv *PrivateKey) ([]byte, error) {
	raw, err := decodeBase64(ciphertext)
	if err != nil {
		return nil, err
	}
	return Decrypt(raw, priv)
}
