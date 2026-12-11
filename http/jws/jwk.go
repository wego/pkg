package jws

import (
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"

	"github.com/lestrrat-go/jwx/v2/jwa"
)

// KeyTypeAKP is the JWK "kty" value for ML-DSA keys (RFC 9964, "Algorithm Key Pair").
const KeyTypeAKP = "AKP"

// JWK is an ML-DSA key in the RFC 9964 "AKP" JWK form. Pub is the raw public
// key, base64url without padding. A private JWK also holds the 32-byte seed
// ("priv"), which only PrivateKey and json.Marshal give out; HasPrivateKey
// reports whether it is there.
//
// jwx v2 has no AKP key type, so this is a plain struct with its own JSON
// methods. The seed sits behind a pointer in an unexported field, and JWK
// implements fmt.Formatter and slog.LogValuer, so fmt (with any verb, also
// for a JWK inside another struct) and slog do not show it. json.Marshal
// writes it, so any JSON encoder given a value that holds a private JWK does
// too: log the JWK itself or its Public copy.
type JWK struct {
	KeyType   string
	Algorithm jwa.SignatureAlgorithm
	KeyID     string
	Pub       string

	// priv is the base64url seed, or nil for a public key. It is never
	// changed in place, so copies of a JWK may share it.
	priv *string
}

// jwkMembers is the JSON form of a JWK.
type jwkMembers struct {
	KeyType   string `json:"kty"`
	Algorithm string `json:"alg"`
	KeyID     string `json:"kid,omitempty"`
	Pub       string `json:"pub"`
	Priv      string `json:"priv,omitempty"`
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
	seed := base64.RawURLEncoding.EncodeToString(key.Bytes())
	jwk.priv = &seed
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

// HasPrivateKey reports whether j holds the private seed.
func (j JWK) HasPrivateKey() bool {
	return j.priv != nil
}

// PrivateKey decodes the private seed. It returns ErrNoPrivateKey for a
// public JWK.
func (j JWK) PrivateKey() (*mldsa.PrivateKey, error) {
	if j.priv == nil {
		return nil, ErrNoPrivateKey
	}
	pub, err := j.PublicKey()
	if err != nil {
		return nil, err
	}
	seed, err := base64.RawURLEncoding.Strict().DecodeString(*j.priv)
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
// case-sensitive (RFC 7517, section 4). Unknown members are ignored. It
// clears j first, so nothing of a key decoded into j before survives, and it
// refuses a present but empty "priv": RFC 9964 needs the 32-byte seed there.
func (j *JWK) UnmarshalJSON(data []byte) error {
	*j = JWK{}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return err
	}
	var alg, priv string
	fields := map[string]*string{
		"kty":  &j.KeyType,
		"alg":  &alg,
		"kid":  &j.KeyID,
		"pub":  &j.Pub,
		"priv": &priv,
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
	if _, present := members["priv"]; present {
		if priv == "" {
			return fmt.Errorf("%w: empty priv", ErrInvalidJWK)
		}
		j.priv = &priv
	}
	return nil
}

// MarshalJSON writes the RFC 9964 members, with "priv" for a private JWK.
func (j JWK) MarshalJSON() ([]byte, error) {
	m := jwkMembers{KeyType: j.KeyType, Algorithm: j.Algorithm.String(), KeyID: j.KeyID, Pub: j.Pub}
	if j.priv != nil {
		m.Priv = *j.priv
	}
	return json.Marshal(m)
}

// Public returns a copy of j without the private seed.
func (j JWK) Public() JWK {
	j.priv = nil
	return j
}

// String describes the key without its private part.
func (j JWK) String() string {
	return fmt.Sprintf("JWK{kty:%s alg:%s kid:%q private:%t}", j.KeyType, j.Algorithm, j.KeyID, j.priv != nil)
}

// Format prints String for every fmt verb, so no verb reaches the seed.
func (j JWK) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, j.String())
}

// LogValue describes the key to slog without its private part.
func (j JWK) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("kty", j.KeyType),
		slog.String("alg", j.Algorithm.String()),
		slog.String("kid", j.KeyID),
		slog.Bool("private", j.priv != nil),
	)
}

func (j JWK) validate() error {
	if j.priv != nil {
		_, err := j.PrivateKey()
		return err
	}
	_, err := j.PublicKey()
	return err
}
