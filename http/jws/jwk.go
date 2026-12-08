package jws

import (
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/lestrrat-go/jwx/v2/jwa"
)

// KeyTypeAKP is the JWK "kty" value for ML-DSA keys (RFC 9964, "Algorithm Key Pair").
const KeyTypeAKP = "AKP"

// JWK is an ML-DSA key in the RFC 9964 "AKP" JWK form. Pub is the raw public
// key and Priv the 32-byte seed, both base64url without padding. Priv is
// empty for a public key.
//
// jwx v2 has no AKP key type, so this is a plain struct for encoding/json.
// Its String and GoString methods leave Priv out, so a JWK printed by fmt
// or a logger does not show the seed. json.Marshal does write Priv.
type JWK struct {
	KeyType   string                 `json:"kty"`
	Algorithm jwa.SignatureAlgorithm `json:"alg"`
	KeyID     string                 `json:"kid,omitempty"`
	Pub       string                 `json:"pub"`
	Priv      string                 `json:"priv,omitempty"`
}

// NewPublicJWK returns the public JWK of key.
func NewPublicJWK(kid string, key *mldsa.PublicKey) (JWK, error) {
	alg, err := AlgorithmOf(key)
	if err != nil {
		return JWK{}, err
	}
	return JWK{
		KeyType:   KeyTypeAKP,
		Algorithm: alg,
		KeyID:     kid,
		Pub:       base64.RawURLEncoding.EncodeToString(key.Bytes()),
	}, nil
}

// NewPrivateJWK returns the private JWK of key, with the seed in Priv.
func NewPrivateJWK(kid string, key *mldsa.PrivateKey) (JWK, error) {
	if key == nil {
		return JWK{}, fmt.Errorf("%w: nil *mldsa.PrivateKey", ErrUnsupportedKey)
	}
	jwk, err := NewPublicJWK(kid, key.PublicKey())
	if err != nil {
		return JWK{}, err
	}
	jwk.Priv = base64.RawURLEncoding.EncodeToString(key.Bytes())
	return jwk, nil
}

// ParseJWK decodes and validates an ML-DSA AKP JWK. When Priv is present,
// Pub must be the public key derived from it.
func ParseJWK(data []byte) (JWK, error) {
	var jwk JWK
	if err := json.Unmarshal(data, &jwk); err != nil {
		return JWK{}, fmt.Errorf("%w: %w", ErrInvalidJWK, err)
	}
	if err := jwk.validate(); err != nil {
		return JWK{}, err
	}
	return jwk, nil
}

// PublicKey decodes Pub.
func (j JWK) PublicKey() (*mldsa.PublicKey, error) {
	if j.KeyType != KeyTypeAKP {
		return nil, fmt.Errorf("%w: kty %q, want %q", ErrInvalidJWK, j.KeyType, KeyTypeAKP)
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(j.Pub)
	if err != nil {
		return nil, fmt.Errorf("%w: pub: %w", ErrInvalidJWK, err)
	}
	pub, err := NewPublicKey(j.Algorithm, raw)
	if err != nil {
		return nil, fmt.Errorf("%w: pub: %w", ErrInvalidJWK, err)
	}
	return pub, nil
}

// PrivateKey decodes Priv. It returns ErrNoPrivateKey for a public JWK.
func (j JWK) PrivateKey() (*mldsa.PrivateKey, error) {
	if j.Priv == "" {
		return nil, ErrNoPrivateKey
	}
	pub, err := j.PublicKey()
	if err != nil {
		return nil, err
	}
	seed, err := base64.RawURLEncoding.Strict().DecodeString(j.Priv)
	if err != nil {
		return nil, fmt.Errorf("%w: priv: %w", ErrInvalidJWK, err)
	}
	priv, err := NewPrivateKey(j.Algorithm, seed)
	if err != nil {
		return nil, fmt.Errorf("%w: priv: %w", ErrInvalidJWK, err)
	}
	if !priv.PublicKey().Equal(pub) {
		return nil, fmt.Errorf("%w: pub is not the public key of priv", ErrInvalidJWK)
	}
	return priv, nil
}

// UnmarshalJSON decodes the JWK members by their exact names. encoding/json
// would otherwise also match "KTY" or "Pub", but JWK member names are
// case-sensitive (RFC 7517, section 4). Unknown members are ignored.
func (j *JWK) UnmarshalJSON(data []byte) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return err
	}
	var alg string
	fields := map[string]*string{
		"kty":  &j.KeyType,
		"alg":  &alg,
		"kid":  &j.KeyID,
		"pub":  &j.Pub,
		"priv": &j.Priv,
	}
	for name, dst := range fields {
		raw, ok := members[name]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return fmt.Errorf("member %q: %w", name, err)
		}
	}
	j.Algorithm = jwa.SignatureAlgorithm(alg)
	return nil
}

// Public returns a copy of j without Priv.
func (j JWK) Public() JWK {
	j.Priv = ""
	return j
}

// String describes the key without its private part.
func (j JWK) String() string {
	return fmt.Sprintf("JWK{kty:%s alg:%s kid:%q private:%t}", j.KeyType, j.Algorithm, j.KeyID, j.Priv != "")
}

// GoString keeps %#v from printing Priv.
func (j JWK) GoString() string {
	return j.String()
}

func (j JWK) validate() error {
	if j.Priv != "" {
		_, err := j.PrivateKey()
		return err
	}
	_, err := j.PublicKey()
	return err
}
