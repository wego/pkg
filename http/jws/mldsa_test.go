package jws_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lestrrat-go/jwx/v2/jwa"
	jwxjws "github.com/lestrrat-go/jwx/v2/jws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wego/pkg/http/jws"
)

var mldsaAlgorithms = []jwa.SignatureAlgorithm{jws.MLDSA44, jws.MLDSA65, jws.MLDSA87}

func Test_AlgorithmNames_MatchRFC9964(t *testing.T) {
	assert.Equal(t, jwa.SignatureAlgorithm("ML-DSA-44"), jws.MLDSA44)
	assert.Equal(t, jwa.SignatureAlgorithm("ML-DSA-65"), jws.MLDSA65)
	assert.Equal(t, jwa.SignatureAlgorithm("ML-DSA-87"), jws.MLDSA87)
	assert.Equal(t, jws.MLDSA65, jws.DefaultAlgorithm)
}

func Test_GenerateKey(t *testing.T) {
	for _, alg := range mldsaAlgorithms {
		t.Run(alg.String(), func(t *testing.T) {
			key, err := jws.GenerateKey(alg)
			require.NoError(t, err)

			got, err := jws.AlgorithmOf(key)
			require.NoError(t, err)
			assert.Equal(t, alg, got)

			got, err = jws.AlgorithmOf(key.PublicKey())
			require.NoError(t, err)
			assert.Equal(t, alg, got)
		})
	}

	_, err := jws.GenerateKey(jwa.ES512)
	assert.ErrorIs(t, err, jws.ErrUnsupportedAlgorithm)
}

func Test_AlgorithmOf_NotMLDSA(t *testing.T) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)

	_, err = jws.AlgorithmOf(ecKey)
	assert.ErrorIs(t, err, jws.ErrUnsupportedKey)
}

func Test_NewPrivateKey_FromSeed(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)

	restored, err := jws.NewPrivateKey(jws.MLDSA65, key.Bytes())
	require.NoError(t, err)
	assert.True(t, key.Equal(restored))
	assert.Len(t, key.Bytes(), mldsa.PrivateKeySize)

	_, err = jws.NewPrivateKey(jws.MLDSA65, key.Bytes()[:31])
	assert.Error(t, err)

	_, err = jws.NewPrivateKey(jwa.HS512, key.Bytes())
	assert.ErrorIs(t, err, jws.ErrUnsupportedAlgorithm)
}

func Test_NewPublicKey_FromBytes(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA87)
	require.NoError(t, err)

	pub, err := jws.NewPublicKey(jws.MLDSA87, key.PublicKey().Bytes())
	require.NoError(t, err)
	assert.True(t, key.PublicKey().Equal(pub))

	// An ML-DSA-87 encoding is not a valid ML-DSA-65 public key.
	_, err = jws.NewPublicKey(jws.MLDSA65, key.PublicKey().Bytes())
	assert.Error(t, err)

	_, err = jws.NewPublicKey(jwa.ES512, key.PublicKey().Bytes())
	assert.ErrorIs(t, err, jws.ErrUnsupportedAlgorithm)
}

// The signer and verifier are registered with jwx, so plain jwx calls work.
func Test_JWX_SignVerify_RoundTrip(t *testing.T) {
	payload := []byte(`{"sub":"payments"}`)
	for _, alg := range mldsaAlgorithms {
		t.Run(alg.String(), func(t *testing.T) {
			key, err := jws.GenerateKey(alg)
			require.NoError(t, err)

			signed, err := jwxjws.Sign(payload, jwxjws.WithKey(alg, key))
			require.NoError(t, err)

			msg, err := jwxjws.Parse(signed)
			require.NoError(t, err)
			require.Len(t, msg.Signatures(), 1)
			assert.Equal(t, alg, msg.Signatures()[0].ProtectedHeaders().Algorithm())

			params, err := jws.Parameters(alg)
			require.NoError(t, err)
			assert.Len(t, msg.Signatures()[0].Signature(), params.SignatureSize())

			got, err := jwxjws.Verify(signed, jwxjws.WithKey(alg, key.PublicKey()))
			require.NoError(t, err)
			assert.Equal(t, payload, got)

			// A private key also verifies, through its public half.
			_, err = jwxjws.Verify(signed, jwxjws.WithKey(alg, key))
			require.NoError(t, err)
		})
	}
}

func Test_JWX_Verify_TamperedPayload(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)

	signed, err := jwxjws.Sign([]byte(`{"amount":100}`), jwxjws.WithKey(jws.MLDSA65, key))
	require.NoError(t, err)

	parts := strings.Split(string(signed), ".")
	require.Len(t, parts, 3)
	tampered, err := json.Marshal(map[string]int{"amount": 1})
	require.NoError(t, err)
	parts[1] = b64(tampered)

	_, err = jwxjws.Verify([]byte(strings.Join(parts, ".")), jwxjws.WithKey(jws.MLDSA65, key.PublicKey()))
	assert.Error(t, err)
}

func Test_JWX_Verify_TamperedSignature(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)

	signed, err := jwxjws.Sign([]byte(`{"amount":100}`), jwxjws.WithKey(jws.MLDSA65, key))
	require.NoError(t, err)

	_, err = jwxjws.Verify(flipSignatureBit(t, signed), jwxjws.WithKey(jws.MLDSA65, key.PublicKey()))
	assert.Error(t, err)
}

func Test_JWX_Verify_WrongKey(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	other, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)

	signed, err := jwxjws.Sign([]byte(`{}`), jwxjws.WithKey(jws.MLDSA65, key))
	require.NoError(t, err)

	_, err = jwxjws.Verify(signed, jwxjws.WithKey(jws.MLDSA65, other.PublicKey()))
	assert.Error(t, err)
}

func Test_JWX_KeyAlgorithmMismatch(t *testing.T) {
	key44, err := jws.GenerateKey(jws.MLDSA44)
	require.NoError(t, err)

	// Signing with an ML-DSA-44 key under the ML-DSA-65 name is refused.
	_, err = jwxjws.Sign([]byte(`{}`), jwxjws.WithKey(jws.MLDSA65, key44))
	assert.ErrorIs(t, err, jws.ErrKeyMismatch)

	signed, err := jwxjws.Sign([]byte(`{}`), jwxjws.WithKey(jws.MLDSA44, key44))
	require.NoError(t, err)

	// Verifying under a different ML-DSA name is refused too.
	_, err = jwxjws.Verify(signed, jwxjws.WithKey(jws.MLDSA65, key44.PublicKey()))
	assert.True(t, jwxjws.IsVerificationError(err), err)

	verifier, err := jwxjws.NewVerifier(jws.MLDSA65)
	require.NoError(t, err)
	err = verifier.Verify([]byte("payload"), make([]byte, mldsa.MLDSA65SignatureSize), key44.PublicKey())
	assert.ErrorIs(t, err, jws.ErrKeyMismatch)
}

func Test_JWX_WrongKeyType(t *testing.T) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)

	_, err = jwxjws.Sign([]byte(`{}`), jwxjws.WithKey(jws.MLDSA65, ecKey))
	assert.ErrorIs(t, err, jws.ErrUnsupportedKey)

	mlKey, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	signed, err := jwxjws.Sign([]byte(`{}`), jwxjws.WithKey(jws.MLDSA65, mlKey))
	require.NoError(t, err)

	_, err = jwxjws.Verify(signed, jwxjws.WithKey(jws.MLDSA65, &ecKey.PublicKey))
	assert.True(t, jwxjws.IsVerificationError(err), err)

	verifier, err := jwxjws.NewVerifier(jws.MLDSA65)
	require.NoError(t, err)
	err = verifier.Verify([]byte("payload"), make([]byte, mldsa.MLDSA65SignatureSize), &ecKey.PublicKey)
	assert.ErrorIs(t, err, jws.ErrUnsupportedKey)
	err = verifier.Verify([]byte("payload"), make([]byte, mldsa.MLDSA65SignatureSize), nil)
	assert.ErrorIs(t, err, jws.ErrUnsupportedKey)
}
