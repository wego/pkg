package jws

import (
	"crypto/mldsa"
	"crypto/rand"
	"fmt"

	"github.com/lestrrat-go/jwx/v2/jwa"
	jwxjws "github.com/lestrrat-go/jwx/v2/jws"
)

// ML-DSA JWS algorithm names, as registered by RFC 9964 in the IANA
// "JSON Web Signature and Encryption Algorithms" registry.
const (
	MLDSA44 jwa.SignatureAlgorithm = "ML-DSA-44"
	MLDSA65 jwa.SignatureAlgorithm = "ML-DSA-65"
	MLDSA87 jwa.SignatureAlgorithm = "ML-DSA-87"
)

// DefaultAlgorithm is the ML-DSA parameter set to use for new keys.
//
// ML-DSA-65 is NIST security category 3. A forged token needs a quantum
// computer at the time the token is used, so tokens carry no
// harvest-now-forge-later exposure, and category 3 leaves a wide margin.
// Its signatures (3309 bytes, about 4.4 KB base64url) leave room for claims
// under the common 8 KB limit on one HTTP header line. ML-DSA-87 signatures
// (4627 bytes, about 6.2 KB) come close to that limit.
const DefaultAlgorithm = MLDSA65

func init() {
	for _, alg := range []jwa.SignatureAlgorithm{MLDSA44, MLDSA65, MLDSA87} {
		jwxjws.RegisterSigner(alg, jwxjws.SignerFactoryFn(func() (jwxjws.Signer, error) {
			return mldsaSigner{alg: alg}, nil
		}))
		jwxjws.RegisterVerifier(alg, jwxjws.VerifierFactoryFn(func() (jwxjws.Verifier, error) {
			return mldsaVerifier{alg: alg}, nil
		}))
	}
}

// Parameters returns the crypto/mldsa parameter set for an ML-DSA algorithm.
func Parameters(alg jwa.SignatureAlgorithm) (mldsa.Parameters, error) {
	switch alg {
	case MLDSA44:
		return mldsa.MLDSA44(), nil
	case MLDSA65:
		return mldsa.MLDSA65(), nil
	case MLDSA87:
		return mldsa.MLDSA87(), nil
	default:
		return mldsa.Parameters{}, fmt.Errorf("%w: %q is not ML-DSA", ErrUnsupportedAlgorithm, alg.String())
	}
}

// AlgorithmOf returns the ML-DSA algorithm of an *mldsa.PrivateKey or
// *mldsa.PublicKey.
func AlgorithmOf(key any) (jwa.SignatureAlgorithm, error) {
	pub, err := mldsaPublicKey(key)
	if err != nil {
		return "", err
	}
	// Parameters.String returns the FIPS 204 name, which RFC 9964 uses as the alg.
	alg := jwa.SignatureAlgorithm(pub.Parameters().String())
	if _, err := Parameters(alg); err != nil {
		return "", err
	}
	return alg, nil
}

// GenerateKey generates a random ML-DSA private key for alg.
func GenerateKey(alg jwa.SignatureAlgorithm) (*mldsa.PrivateKey, error) {
	params, err := Parameters(alg)
	if err != nil {
		return nil, err
	}
	return mldsa.GenerateKey(params)
}

// NewPrivateKey rebuilds an ML-DSA private key from its 32-byte seed, the form
// that RFC 9964 uses for the JWK "priv" member and that
// (*mldsa.PrivateKey).Bytes returns.
func NewPrivateKey(alg jwa.SignatureAlgorithm, seed []byte) (*mldsa.PrivateKey, error) {
	params, err := Parameters(alg)
	if err != nil {
		return nil, err
	}
	return mldsa.NewPrivateKey(params, seed)
}

// NewPublicKey decodes a raw ML-DSA public key, the form that
// (*mldsa.PublicKey).Bytes returns.
func NewPublicKey(alg jwa.SignatureAlgorithm, encoded []byte) (*mldsa.PublicKey, error) {
	params, err := Parameters(alg)
	if err != nil {
		return nil, err
	}
	return mldsa.NewPublicKey(params, encoded)
}

// mldsaPublicKey returns the public key of an ML-DSA private or public key.
// A nil key, or a zero-value one with no parameter set (crypto/mldsa panics
// on its Parameters), is refused.
func mldsaPublicKey(key any) (*mldsa.PublicKey, error) {
	switch k := key.(type) {
	case *mldsa.PublicKey:
		if k != nil && *k != (mldsa.PublicKey{}) {
			return k, nil
		}
	case *mldsa.PrivateKey:
		if k != nil && *k != (mldsa.PrivateKey{}) {
			return k.PublicKey(), nil
		}
	}
	return nil, fmt.Errorf("%w: want a non-zero *mldsa.PrivateKey or *mldsa.PublicKey, got %T", ErrUnsupportedKey, key)
}

// checkParameters fails when key's parameter set is not the one alg names.
func checkParameters(alg jwa.SignatureAlgorithm, key *mldsa.PublicKey) error {
	params, err := Parameters(alg)
	if err != nil {
		return err
	}
	if key.Parameters() != params {
		return fmt.Errorf("%w: %s key used with %s", ErrKeyMismatch, key.Parameters(), alg)
	}
	return nil
}

// mldsaSigner implements jws.Signer for one ML-DSA parameter set.
type mldsaSigner struct {
	alg jwa.SignatureAlgorithm
}

func (s mldsaSigner) Algorithm() jwa.SignatureAlgorithm {
	return s.alg
}

// Sign signs payload with an *mldsa.PrivateKey. It uses hedged (randomized)
// signing and the empty context string that RFC 9964 requires.
func (s mldsaSigner) Sign(payload []byte, key any) ([]byte, error) {
	sk, ok := key.(*mldsa.PrivateKey)
	if !ok || sk == nil || *sk == (mldsa.PrivateKey{}) {
		return nil, fmt.Errorf("%w: %s signing needs a non-zero *mldsa.PrivateKey, got %T", ErrUnsupportedKey, s.alg, key)
	}
	if err := checkParameters(s.alg, sk.PublicKey()); err != nil {
		return nil, err
	}
	return sk.Sign(rand.Reader, payload, nil)
}

// mldsaVerifier implements jws.Verifier for one ML-DSA parameter set.
type mldsaVerifier struct {
	alg jwa.SignatureAlgorithm
}

// Verify checks signature over payload with an *mldsa.PublicKey, or with the
// public half of an *mldsa.PrivateKey.
func (v mldsaVerifier) Verify(payload, signature []byte, key any) error {
	pk, err := mldsaPublicKey(key)
	if err != nil {
		return err
	}
	if err := checkParameters(v.alg, pk); err != nil {
		return err
	}
	return mldsa.Verify(pk, payload, signature, nil)
}
