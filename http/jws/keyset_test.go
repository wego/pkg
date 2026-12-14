package jws_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"
	jwxjws "github.com/lestrrat-go/jwx/v2/jws"
	"github.com/lestrrat-go/jwx/v2/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wego/pkg/http/jws"
)

const (
	issuer   = "client-a"
	audience = "payments"
)

type keyFixture struct {
	es512   *ecdsa.PrivateKey
	mldsa65 *mldsa.PrivateKey
	mldsa87 *mldsa.PrivateKey
}

func newKeyFixture(t *testing.T) keyFixture {
	t.Helper()

	es512, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)
	mldsa65, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	mldsa87, err := jws.GenerateKey(jws.MLDSA87)
	require.NoError(t, err)

	return keyFixture{es512: es512, mldsa65: mldsa65, mldsa87: mldsa87}
}

// keySet holds an old ES512 key and two ML-DSA keys, as a client would during a rotation.
func (f keyFixture) keySet(t *testing.T, opts ...jws.KeySetOption) *jws.KeySet {
	t.Helper()

	set, err := jws.NewKeySet([]jws.Key{
		{ID: "es-1", Algorithm: jwa.ES512, Key: &f.es512.PublicKey},
		{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65.PublicKey()},
		{ID: "pq-2", Algorithm: jws.MLDSA87, Key: f.mldsa87.PublicKey()},
	}, opts...)
	require.NoError(t, err)
	return set
}

func newToken(t *testing.T, exp time.Time) jwt.Token {
	t.Helper()

	tok, err := jwt.NewBuilder().
		Issuer(issuer).
		Audience([]string{audience}).
		IssuedAt(time.Now()).
		Expiration(exp).
		Build()
	require.NoError(t, err)
	return tok
}

func parseOpts() []jwt.ValidateOption {
	return []jwt.ValidateOption{jwt.WithIssuer(issuer), jwt.WithAudience(audience)}
}

func Test_KeySet_VerifiesEachKeyByKid(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	signers := []jws.Key{
		{ID: "es-1", Algorithm: jwa.ES512, Key: f.es512},
		{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65},
		{ID: "pq-2", Algorithm: jws.MLDSA87, Key: f.mldsa87},
	}
	for _, key := range signers {
		t.Run(key.ID, func(t *testing.T) {
			signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), key)
			require.NoError(t, err)

			msg, err := jwxjws.Parse(signed)
			require.NoError(t, err)
			hdr := msg.Signatures()[0].ProtectedHeaders()
			assert.Equal(t, key.ID, hdr.KeyID())
			assert.Equal(t, key.Algorithm, hdr.Algorithm())
			assert.Equal(t, "JWT", hdr.Type())

			tok, err := set.ParseJWT(signed, parseOpts()...)
			require.NoError(t, err)
			assert.Equal(t, issuer, tok.Issuer())

			// The set also plugs straight into jwt.Parse.
			_, err = jwt.Parse(signed, jwt.WithKeyProvider(set), jwt.WithIssuer(issuer), jwt.WithAudience(audience))
			require.NoError(t, err)
		})
	}
}

func Test_KeySet_Verify_RawJWS(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	payload := []byte("hello")
	signed, err := jws.Sign(payload, jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)

	got, err := set.Verify(signed)
	require.NoError(t, err)
	assert.Equal(t, payload, got)
}

func Test_KeySet_TamperedToken(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)

	_, err = set.ParseJWT(flipSignatureBit(t, signed), parseOpts()...)
	assert.Error(t, err)

	// Swap in claims from another token, keeping the original header and signature.
	other, err := jws.SignJWT(newToken(t, time.Now().Add(time.Hour)), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)
	_, err = set.ParseJWT(spliceClaims(t, signed, other), parseOpts()...)
	assert.Error(t, err)
}

// Test_KeySet_KidPicksAmongSameAlg pins that the kid alone picks the key: in
// a set of two keys with the same algorithm, a token labelled with one kid
// but signed by the other key fails, so key selection does not try every key
// of the token's alg.
func Test_KeySet_KidPicksAmongSameAlg(t *testing.T) {
	a, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	b, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	set, err := jws.NewKeySet([]jws.Key{
		{ID: "a", Algorithm: jws.MLDSA65, Key: a.PublicKey()},
		{ID: "b", Algorithm: jws.MLDSA65, Key: b.PublicKey()},
	})
	require.NoError(t, err)

	signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "b", Algorithm: jws.MLDSA65, Key: b})
	require.NoError(t, err)
	_, err = set.ParseJWT(signed, parseOpts()...)
	require.NoError(t, err, "b's token verifies under b's kid")

	// Signed by b but labelled with a's kid, so only a's key may be tried.
	mislabelled, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "a", Algorithm: jws.MLDSA65, Key: b})
	require.NoError(t, err)
	_, err = set.ParseJWT(mislabelled, parseOpts()...)
	assert.True(t, jwxjws.IsVerificationError(err), "want a verification error, got %v", err)
}

func Test_KeySet_WrongKid(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	// Signed with a key outside the set, but labelled with the kid of a key in it.
	other, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: other})
	require.NoError(t, err)

	_, err = set.ParseJWT(signed, parseOpts()...)
	assert.Error(t, err)
}

func Test_KeySet_UnknownKid(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t, jws.WithDefaultKeyID("es-1"))

	signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "pq-9", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)

	// An unknown kid never falls back to the default key.
	_, err = set.ParseJWT(signed, parseOpts()...)
	assert.ErrorIs(t, err, jws.ErrUnknownKeyID)
}

func Test_KeySet_WrongAlgorithm(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	t.Run("ES512 token under an ML-DSA kid", func(t *testing.T) {
		tok := newToken(t, time.Now().Add(time.Minute))
		signed, err := signWithKid(tok, jwa.ES512, f.es512, "pq-1")
		require.NoError(t, err)

		_, err = set.ParseJWT(signed, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrAlgorithmMismatch)
	})

	t.Run("ML-DSA-87 token under the ML-DSA-65 kid", func(t *testing.T) {
		tok := newToken(t, time.Now().Add(time.Minute))
		signed, err := signWithKid(tok, jws.MLDSA87, f.mldsa87, "pq-1")
		require.NoError(t, err)

		_, err = set.ParseJWT(signed, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrAlgorithmMismatch)
	})

	t.Run("HS512 keyed with the public key bytes", func(t *testing.T) {
		tok := newToken(t, time.Now().Add(time.Minute))
		signed, err := signWithKid(tok, jwa.HS512, f.mldsa65.PublicKey().Bytes(), "pq-1")
		require.NoError(t, err)

		_, err = set.ParseJWT(signed, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrAlgorithmMismatch)
	})
}

func Test_KeySet_ExpiredToken(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	signed, err := jws.SignJWT(newToken(t, time.Now().Add(-time.Minute)), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)

	_, err = set.ParseJWT(signed, parseOpts()...)
	assert.ErrorIs(t, err, jwt.ErrTokenExpired())
}

// Test_KeySet_ParseJWT_RefusesZeroExpiry pins that an "exp" that jwx reads as
// unset (its Unix time is 0) fails: jwx skips the expiry check for it, also
// under jwt.WithRequiredClaim("exp"), so the token would never expire.
func Test_KeySet_ParseJWT_RefusesZeroExpiry(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)
	opts := append(parseOpts(), jwt.WithRequiredClaim("exp"))

	for _, exp := range []string{"0", "0.5", "0e0", `"0001-01-01T00:00:00Z"`} {
		t.Run("exp "+exp, func(t *testing.T) {
			payload := `{"iss":"` + issuer + `","aud":"` + audience + `","exp":` + exp + `}`
			signed, err := signWithHeaders([]byte(payload), jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": "JWT"})
			require.NoError(t, err)

			_, err = set.ParseJWT(signed, opts...)
			assert.ErrorIs(t, err, jws.ErrInvalidToken)
		})
	}

	t.Run("exp of 1 is expired, not unset", func(t *testing.T) {
		payload := `{"iss":"` + issuer + `","aud":"` + audience + `","exp":1}`
		signed, err := signWithHeaders([]byte(payload), jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": "JWT"})
		require.NoError(t, err)

		_, err = set.ParseJWT(signed, opts...)
		assert.ErrorIs(t, err, jwt.ErrTokenExpired())
	})
}

// Test_KeySet_ParseJWT_RefusesKeyShapedClaims pins that a payload that jwx
// reads as a JWK or JWK set (a top-level "kty" or "keys" and no "aud") fails
// with the package error, not jwx's "unsupported format".
func Test_KeySet_ParseJWT_RefusesKeyShapedClaims(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	for name, payload := range map[string]string{
		"kty claim":  `{"iss":"` + issuer + `","kty":"EC"}`,
		"keys claim": `{"iss":"` + issuer + `","keys":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			signed, err := signWithHeaders([]byte(payload), jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": "JWT"})
			require.NoError(t, err)

			_, err = set.ParseJWT(signed, jwt.WithIssuer(issuer))
			assert.ErrorIs(t, err, jws.ErrInvalidToken)
		})
	}
}

// A caller cannot drop the default exp, nbf and iat checks: ParseJWT pins
// jwt.WithResetValidators(false) after the caller's options.
func Test_KeySet_ResetValidatorsKeepsExpiryCheck(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	signed, err := jws.SignJWT(newToken(t, time.Now().Add(-time.Hour)), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)
	noop := jwt.ValidatorFunc(func(context.Context, jwt.Token) jwt.ValidationError { return nil })

	_, err = set.ParseJWT(signed, append(parseOpts(), jwt.WithResetValidators(true), jwt.WithValidator(noop))...)
	assert.ErrorIs(t, err, jwt.ErrTokenExpired())
}

func Test_KeySet_MissingKid(t *testing.T) {
	f := newKeyFixture(t)

	// Clients sign ES512 tokens without a kid today.
	legacy, err := jwt.Sign(newToken(t, time.Now().Add(time.Minute)), jwt.WithKey(jwa.ES512, f.es512))
	require.NoError(t, err)

	t.Run("no default key", func(t *testing.T) {
		_, err := f.keySet(t).ParseJWT(legacy, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrMissingKeyID)
	})

	t.Run("default key verifies a token without kid", func(t *testing.T) {
		_, err := f.keySet(t, jws.WithDefaultKeyID("es-1")).ParseJWT(legacy, parseOpts()...)
		assert.NoError(t, err)
	})

	// The default key is for legacy JWTs through ParseJWT. Sign always sets a
	// kid, so Verify refuses a kid-less token even with no typ: else a legacy
	// JWT that leaves typ out would pass as a signed body.
	t.Run("Verify refuses a token without kid", func(t *testing.T) {
		claims, err := json.Marshal(newToken(t, time.Now().Add(time.Minute)))
		require.NoError(t, err)
		untyped, err := jwxjws.Sign(claims, jwxjws.WithKey(jwa.ES512, f.es512))
		require.NoError(t, err)
		set := f.keySet(t, jws.WithDefaultKeyID("es-1"))

		_, err = set.Verify(untyped)
		assert.ErrorIs(t, err, jws.ErrMissingKeyID)
		_, err = set.ParseJWT(untyped, parseOpts()...)
		assert.NoError(t, err, "ParseJWT still takes the legacy token")
	})

	t.Run("default key does not verify another key's token", func(t *testing.T) {
		pq, err := jwt.Sign(newToken(t, time.Now().Add(time.Minute)), jwt.WithKey(jws.MLDSA65, f.mldsa65))
		require.NoError(t, err)

		_, err = f.keySet(t, jws.WithDefaultKeyID("es-1")).ParseJWT(pq, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrAlgorithmMismatch)
	})
}

func Test_KeySet_ClaimChecksStillApply(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)

	_, err = set.ParseJWT(signed, jwt.WithIssuer("client-b"), jwt.WithAudience(audience))
	assert.Error(t, err)
}

func Test_KeySet_AcceptsPEMParsedJWK(t *testing.T) {
	// payments loads client ES512 keys with jwk.ParseKey(pem, jwk.WithPEM(true)).
	f := newKeyFixture(t)
	der, err := x509.MarshalPKIXPublicKey(&f.es512.PublicKey)
	require.NoError(t, err)
	pemKey, err := jwk.ParseKey(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), jwk.WithPEM(true))
	require.NoError(t, err)

	set, err := jws.NewKeySet([]jws.Key{{ID: "es-1", Algorithm: jwa.ES512, Key: pemKey}})
	require.NoError(t, err)

	signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "es-1", Algorithm: jwa.ES512, Key: f.es512})
	require.NoError(t, err)
	_, err = set.ParseJWT(signed, parseOpts()...)
	assert.NoError(t, err)
}

func Test_KeySet_StoresPublicKeysOnly(t *testing.T) {
	f := newKeyFixture(t)

	set, err := jws.NewKeySet([]jws.Key{
		{ID: "es-1", Algorithm: jwa.ES512, Key: f.es512},
		{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65},
	})
	require.NoError(t, err)

	for _, kid := range []string{"es-1", "pq-1"} {
		key, ok := set.Key(kid)
		require.True(t, ok, kid)
		assert.IsType(t, map[string]any{
			"es-1": &ecdsa.PublicKey{},
			"pq-1": &mldsa.PublicKey{},
		}[kid], key.Key, kid)
	}

	esKey, _ := set.Key("es-1")
	assert.NotSame(t, &f.es512.PublicKey, esKey.Key, "must not point into the private key")

	_, ok := set.Key("missing")
	assert.False(t, ok)
	assert.Equal(t, []string{"es-1", "pq-1"}, set.KeyIDs())
}

// Test_KeySet_KeysAreCopies pins that the set shares no key memory with its
// callers: changing the key given to NewKeySet, or the key that Key returns,
// does not let another key's token verify.
func Test_KeySet_KeysAreCopies(t *testing.T) {
	f := newKeyFixture(t)
	otherEC, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)
	otherPQ, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)

	tokenBy := func(t *testing.T, kid string, alg jwa.SignatureAlgorithm, key any) []byte {
		t.Helper()
		signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: kid, Algorithm: alg, Key: key})
		require.NoError(t, err)
		return signed
	}

	t.Run("changing the caller's ECDSA key", func(t *testing.T) {
		callerKey := &ecdsa.PublicKey{Curve: f.es512.Curve, X: new(big.Int).Set(f.es512.X), Y: new(big.Int).Set(f.es512.Y)}
		set, err := jws.NewKeySet([]jws.Key{{ID: "es-1", Algorithm: jwa.ES512, Key: callerKey}})
		require.NoError(t, err)

		callerKey.X.Set(otherEC.X)
		callerKey.Y.Set(otherEC.Y)

		_, err = set.ParseJWT(tokenBy(t, "es-1", jwa.ES512, otherEC), parseOpts()...)
		assert.Error(t, err, "a token by another key must not verify")
		_, err = set.ParseJWT(tokenBy(t, "es-1", jwa.ES512, f.es512), parseOpts()...)
		assert.NoError(t, err, "the registered key still verifies")
	})

	t.Run("changing the ECDSA key that Key returns", func(t *testing.T) {
		set := f.keySet(t)
		k, ok := set.Key("es-1")
		require.True(t, ok)

		*k.Key.(*ecdsa.PublicKey) = otherEC.PublicKey

		_, err := set.ParseJWT(tokenBy(t, "es-1", jwa.ES512, otherEC), parseOpts()...)
		assert.Error(t, err, "a token by another key must not verify")
		_, err = set.ParseJWT(tokenBy(t, "es-1", jwa.ES512, f.es512), parseOpts()...)
		assert.NoError(t, err, "the registered key still verifies")
	})

	t.Run("changing the ML-DSA key that Key returns", func(t *testing.T) {
		set := f.keySet(t)
		k, ok := set.Key("pq-1")
		require.True(t, ok)

		*k.Key.(*mldsa.PublicKey) = *otherPQ.PublicKey()

		_, err := set.ParseJWT(tokenBy(t, "pq-1", jws.MLDSA65, otherPQ), parseOpts()...)
		assert.Error(t, err, "a token by another key must not verify")
		_, err = set.ParseJWT(tokenBy(t, "pq-1", jws.MLDSA65, f.mldsa65), parseOpts()...)
		assert.NoError(t, err, "the registered key still verifies")
	})

	t.Run("changing the caller's ML-DSA key", func(t *testing.T) {
		callerKey, err := jws.NewPublicKey(jws.MLDSA65, f.mldsa65.PublicKey().Bytes())
		require.NoError(t, err)
		set, err := jws.NewKeySet([]jws.Key{{ID: "pq-1", Algorithm: jws.MLDSA65, Key: callerKey}})
		require.NoError(t, err)

		*callerKey = *otherPQ.PublicKey()

		_, err = set.ParseJWT(tokenBy(t, "pq-1", jws.MLDSA65, otherPQ), parseOpts()...)
		assert.Error(t, err, "a token by another key must not verify")
	})
}

// Test_KeySet_RefusesCriticalHeader pins RFC 7515, section 4.1.11: no
// extension is understood, so a token that lists any "crit" header fails.
func Test_KeySet_RefusesCriticalHeader(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)
	claims, err := json.Marshal(newToken(t, time.Now().Add(time.Minute)))
	require.NoError(t, err)

	hdrs := jwxjws.NewHeaders()
	require.NoError(t, hdrs.Set(jwxjws.KeyIDKey, "pq-1"))
	require.NoError(t, hdrs.Set(jwxjws.TypeKey, "JWT"))
	require.NoError(t, hdrs.Set(jwxjws.CriticalKey, []string{"zzz"}))
	require.NoError(t, hdrs.Set("zzz", "x"))
	signed, err := jwxjws.Sign(claims, jwxjws.WithKey(jws.MLDSA65, f.mldsa65, jwxjws.WithProtectedHeaders(hdrs)))
	require.NoError(t, err)

	_, err = set.ParseJWT(signed, parseOpts()...)
	assert.ErrorIs(t, err, jws.ErrInvalidToken, "ParseJWT")

	// Verify refuses a JWT by its typ, so it needs a token without one.
	require.NoError(t, hdrs.Remove(jwxjws.TypeKey))
	body, err := jwxjws.Sign([]byte("body"), jwxjws.WithKey(jws.MLDSA65, f.mldsa65, jwxjws.WithProtectedHeaders(hdrs)))
	require.NoError(t, err)
	_, err = set.Verify(body)
	assert.ErrorIs(t, err, jws.ErrInvalidToken, "Verify")
}

// Test_KeySet_RefusesNonCanonicalEncoding pins the canonical compact form:
// jwx decodes segments leniently and verifies their re-encoding, so a token
// rewritten with a newline, "=" padding or non-zero padding bits would still
// verify. Each segment must be the canonical base64url of its bytes.
func Test_KeySet_RefusesNonCanonicalEncoding(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)
	key := jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65}

	signedJWT, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), key)
	require.NoError(t, err)
	_, err = set.ParseJWT(signedJWT, parseOpts()...)
	require.NoError(t, err, "the canonical JWT verifies")
	for name, token := range nonCanonicalVariants(t, signedJWT) {
		t.Run("ParseJWT: "+name, func(t *testing.T) {
			_, err := set.ParseJWT(token, parseOpts()...)
			assert.ErrorIs(t, err, jws.ErrInvalidToken)
		})
	}

	// Verify refuses a JWT by its typ, so it needs a token from Sign to reach
	// the canonical-form check.
	signedBody, err := jws.Sign([]byte(`{"body":"signed"}`), key)
	require.NoError(t, err)
	_, err = set.Verify(signedBody)
	require.NoError(t, err, "the canonical body verifies")
	for name, token := range nonCanonicalVariants(t, signedBody) {
		t.Run("Verify: "+name, func(t *testing.T) {
			_, err := set.Verify(token)
			assert.ErrorIs(t, err, jws.ErrInvalidToken)
		})
	}

	// Each segment is canonical base64url, so only the segment count refuses
	// these. Without it, the payload lookup in ParseJWT panics.
	for name, token := range map[string][]byte{
		"one segment":  []byte("abcd"),
		"two segments": []byte("abcd.abcd"),
	} {
		t.Run("ParseJWT: "+name, func(t *testing.T) {
			_, err := set.ParseJWT(token, parseOpts()...)
			assert.ErrorIs(t, err, jws.ErrInvalidToken)
		})
		t.Run("Verify: "+name, func(t *testing.T) {
			_, err := set.Verify(token)
			assert.ErrorIs(t, err, jws.ErrInvalidToken)
		})
	}
}

// nonCanonicalVariants returns signed rewritten in forms that jwx decodes to
// the same bytes but that are not the canonical compact form.
func nonCanonicalVariants(t *testing.T, signed []byte) map[string][]byte {
	t.Helper()
	parts := splitCompact(t, signed)
	join := func(p []string) []byte { return []byte(strings.Join(p, ".")) }

	withNewline := slices.Clone(parts)
	withNewline[2] = withNewline[2][:100] + "\n" + withNewline[2][100:]

	withPadding := slices.Clone(parts)
	withPadding[1] += strings.Repeat("=", (4-len(parts[1])%4)%4)
	if len(parts[1])%4 == 0 {
		withPadding[1] += "===="
	}

	withPaddingBits := slices.Clone(parts)
	padded := -1
	for i, seg := range parts {
		if len(seg)%4 != 0 {
			padded = i
			break
		}
	}
	require.GreaterOrEqual(t, padded, 0, "a segment with padding bits")
	withPaddingBits[padded] = withPaddingBitSet(t, parts[padded])

	return map[string][]byte{
		"newline in the signature":       join(withNewline),
		"= padding on the payload":       join(withPadding),
		"non-zero padding bits":          join(withPaddingBits),
		"newline after the token":        append(slices.Clone(signed), '\n'),
		"standard base64 in the payload": join([]string{parts[0], strings.NewReplacer("-", "+", "_", "/").Replace(parts[1]) + "+", parts[2]}),
	}
}

// Test_KeySet_RefusesUnencodedPayload pins that a "b64" header fails even
// without "crit": jwx honors "b64": false on its own (RFC 7797).
func Test_KeySet_RefusesUnencodedPayload(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	hdrs := jwxjws.NewHeaders()
	require.NoError(t, hdrs.Set(jwxjws.KeyIDKey, "pq-1"))
	require.NoError(t, hdrs.Set("b64", false))
	// With no typ, Verify reaches FetchKeys, and "abcd" is also canonical
	// base64url, so only the b64 check refuses it there.
	signed, err := jwxjws.Sign([]byte("abcd"), jwxjws.WithKey(jws.MLDSA65, f.mldsa65, jwxjws.WithProtectedHeaders(hdrs)))
	require.NoError(t, err)
	require.Equal(t, "abcd", splitCompact(t, signed)[1])

	_, err = set.Verify(signed)
	assert.ErrorIs(t, err, jws.ErrInvalidToken, "Verify")
	_, err = set.ParseJWT(signed, parseOpts()...)
	assert.ErrorIs(t, err, jws.ErrInvalidToken, "ParseJWT")
}

// mutatingSink overwrites every ECDSA key it receives with replacement.
type mutatingSink struct {
	replacement *ecdsa.PublicKey
}

func (s mutatingSink) Key(_ jwa.SignatureAlgorithm, key any) {
	if k, ok := key.(*ecdsa.PublicKey); ok {
		*k = *s.replacement
	}
}

// Test_KeySet_FetchKeysGivesCopies pins that a KeySink cannot change the set
// through the key FetchKeys hands it.
func Test_KeySet_FetchKeysGivesCopies(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)
	other, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)

	hdrs := jwxjws.NewHeaders()
	require.NoError(t, hdrs.Set(jwxjws.KeyIDKey, "es-1"))
	require.NoError(t, hdrs.Set(jwxjws.AlgorithmKey, jwa.ES512))
	sig := jwxjws.NewSignature()
	sig.SetProtectedHeaders(hdrs)
	require.NoError(t, set.FetchKeys(context.Background(), mutatingSink{replacement: &other.PublicKey}, sig, nil))

	byOther, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "es-1", Algorithm: jwa.ES512, Key: other})
	require.NoError(t, err)
	_, err = set.ParseJWT(byOther, parseOpts()...)
	assert.Error(t, err, "a token by another key must not verify")
}

// Test_KeySet_CopiesPrivateKeyInput pins the copy for an *ecdsa.PrivateKey
// given to NewKeySet: changing it afterwards does not change the set.
func Test_KeySet_CopiesPrivateKeyInput(t *testing.T) {
	caller, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)
	original := &ecdsa.PrivateKey{PublicKey: ecdsa.PublicKey{Curve: caller.Curve, X: new(big.Int).Set(caller.X), Y: new(big.Int).Set(caller.Y)}, D: new(big.Int).Set(caller.D)}
	other, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)
	set, err := jws.NewKeySet([]jws.Key{{ID: "es-1", Algorithm: jwa.ES512, Key: caller}})
	require.NoError(t, err)

	caller.X.Set(other.X)
	caller.Y.Set(other.Y)

	byOther, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "es-1", Algorithm: jwa.ES512, Key: other})
	require.NoError(t, err)
	_, err = set.ParseJWT(byOther, parseOpts()...)
	assert.Error(t, err, "a token by another key must not verify")
	byOriginal, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "es-1", Algorithm: jwa.ES512, Key: original})
	require.NoError(t, err)
	_, err = set.ParseJWT(byOriginal, parseOpts()...)
	assert.NoError(t, err, "the registered key still verifies")
}

// Test_ZeroValueMLDSAKeys pins that an ML-DSA key with no parameter set is
// refused like a nil key. crypto/mldsa panics on such a key's Parameters.
func Test_ZeroValueMLDSAKeys(t *testing.T) {
	f := newKeyFixture(t)

	t.Run("NewKeySet", func(t *testing.T) {
		for name, key := range map[string]any{"public": &mldsa.PublicKey{}, "private": &mldsa.PrivateKey{}} {
			_, err := jws.NewKeySet([]jws.Key{{ID: "pq", Algorithm: jws.MLDSA65, Key: key}})
			assert.ErrorIs(t, err, jws.ErrUnsupportedKey, name)
		}
	})

	t.Run("SignJWT", func(t *testing.T) {
		_, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "pq", Algorithm: jws.MLDSA65, Key: &mldsa.PrivateKey{}})
		assert.ErrorIs(t, err, jws.ErrUnsupportedKey)
	})

	t.Run("AlgorithmOf", func(t *testing.T) {
		_, err := jws.AlgorithmOf(&mldsa.PublicKey{})
		assert.ErrorIs(t, err, jws.ErrUnsupportedKey)
	})

	t.Run("jws.Verify with WithKey", func(t *testing.T) {
		signed, err := jws.Sign([]byte("x"), jws.Key{ID: "pq", Algorithm: jws.MLDSA65, Key: f.mldsa65})
		require.NoError(t, err)

		// jwx folds verifier errors into its own verification error.
		_, err = jwxjws.Verify(signed, jwxjws.WithKey(jws.MLDSA65, &mldsa.PublicKey{}))
		assert.True(t, jwxjws.IsVerificationError(err), err)

		verifier, err := jwxjws.NewVerifier(jws.MLDSA65)
		require.NoError(t, err)
		err = verifier.Verify([]byte("x"), make([]byte, mldsa.MLDSA65SignatureSize), &mldsa.PublicKey{})
		assert.ErrorIs(t, err, jws.ErrUnsupportedKey)
	})
}

// Test_KeySet_ParseJWT_TimeOptions pins that a caller cannot widen the time
// checks: the clock cannot be replaced, and skew is capped at five minutes.
func Test_KeySet_ParseJWT_TimeOptions(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)
	sign := func(t *testing.T, exp time.Time) []byte {
		t.Helper()
		signed, err := jws.SignJWT(newToken(t, exp), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
		require.NoError(t, err)
		return signed
	}

	t.Run("skew above five minutes is refused", func(t *testing.T) {
		_, err := set.ParseJWT(sign(t, time.Now().Add(-time.Hour)), append(parseOpts(), jwt.WithAcceptableSkew(24*time.Hour))...)
		assert.ErrorIs(t, err, jws.ErrInvalidOption)
	})

	// jwx negates the skew for "nbf" and "iat", and -1 * math.MinInt64 wraps
	// back to math.MinInt64, so that skew turns both checks off.
	t.Run("negative skew is refused", func(t *testing.T) {
		tok, err := jwt.NewBuilder().Issuer(issuer).Audience([]string{audience}).
			NotBefore(time.Now().Add(24 * time.Hour)).IssuedAt(time.Now().Add(24 * time.Hour)).Build()
		require.NoError(t, err)
		signed, err := jws.SignJWT(tok, jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
		require.NoError(t, err)
		for _, skew := range []time.Duration{time.Duration(math.MinInt64), -time.Second} {
			_, err := set.ParseJWT(signed, append(parseOpts(), jwt.WithAcceptableSkew(skew))...)
			assert.ErrorIs(t, err, jws.ErrInvalidOption, "skew %v", skew)
		}
	})

	t.Run("skew of five minutes is accepted", func(t *testing.T) {
		_, err := set.ParseJWT(sign(t, time.Now().Add(-time.Minute)), append(parseOpts(), jwt.WithAcceptableSkew(5*time.Minute))...)
		assert.NoError(t, err)
	})

	t.Run("a replaced clock is refused", func(t *testing.T) {
		past := jwt.ClockFunc(func() time.Time { return time.Now().Add(-2 * time.Hour) })
		_, err := set.ParseJWT(sign(t, time.Now().Add(-time.Hour)), append(parseOpts(), jwt.WithClock(past))...)
		assert.ErrorIs(t, err, jws.ErrInvalidOption)
	})

	// jwx truncates both the clock and the claim, so a large truncation
	// accepts a token that expired long ago.
	t.Run("truncation above one second is refused", func(t *testing.T) {
		_, err := set.ParseJWT(sign(t, time.Now().Add(-time.Hour)), append(parseOpts(), jwt.WithTruncation(100000*time.Hour), jwt.WithAcceptableSkew(time.Minute))...)
		assert.ErrorIs(t, err, jws.ErrInvalidOption)
	})

	t.Run("truncation of one second or less is accepted", func(t *testing.T) {
		for _, trunc := range []time.Duration{0, time.Second} {
			_, err := set.ParseJWT(sign(t, time.Now().Add(time.Minute)), append(parseOpts(), jwt.WithTruncation(trunc))...)
			assert.NoError(t, err, "truncation %v", trunc)
		}
	})
}

// Test_KeySet_ParseJWT_RefusesNestedJWS pins that the payload must be a JSON
// object: jwt.Parse would otherwise verify a JWS nested in the payload and
// return the inner token's claims, skipping the canonical-form check on it.
func Test_KeySet_ParseJWT_RefusesNestedJWS(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)
	inner, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)
	outer, err := signWithHeaders(inner, jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": "JWT"})
	require.NoError(t, err)

	_, err = set.ParseJWT(outer, parseOpts()...)
	assert.ErrorIs(t, err, jws.ErrInvalidToken)

	// A JSON-serialized JWS is itself a JSON object, so the object check alone
	// does not catch it: jwt.Parse would verify it as a second layer and
	// return its claims, never validating the outer token's own.
	t.Run("JSON-serialized inner JWS", func(t *testing.T) {
		claims, err := json.Marshal(newToken(t, time.Now().Add(time.Minute)))
		require.NoError(t, err)
		hdrs := jwxjws.NewHeaders()
		require.NoError(t, hdrs.Set(jwxjws.KeyIDKey, "pq-1"))
		require.NoError(t, hdrs.Set(jwxjws.TypeKey, "JWT"))
		flat, err := jwxjws.Sign(claims, jwxjws.WithJSON(), jwxjws.WithKey(jws.MLDSA65, f.mldsa65, jwxjws.WithProtectedHeaders(hdrs)))
		require.NoError(t, err)
		// jwx signs one key in the flattened form, which jwt.Parse reads as
		// claims; the general form (with "signatures") is the one it unwraps.
		var sig struct {
			Payload   string `json:"payload"`
			Protected string `json:"protected"`
			Signature string `json:"signature"`
		}
		require.NoError(t, json.Unmarshal(flat, &sig))
		inner, err := json.Marshal(map[string]any{
			"payload":    sig.Payload,
			"signatures": []map[string]string{{"protected": sig.Protected, "signature": sig.Signature}},
		})
		require.NoError(t, err)
		outer, err := signWithHeaders(inner, jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": "JWT"})
		require.NoError(t, err)

		_, err = set.ParseJWT(outer, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrInvalidToken)
	})
}

// Test_NewKeySet_JWKKeyID pins that a jwk.Key's own kid must match Key.ID, as
// for Sign, so a rotation typo cannot register a key under another kid.
func Test_NewKeySet_JWKKeyID(t *testing.T) {
	f := newKeyFixture(t)
	withKid := func(t *testing.T, kid string) jwk.Key {
		t.Helper()
		k, err := jwk.FromRaw(&f.es512.PublicKey)
		require.NoError(t, err)
		require.NoError(t, k.Set(jwk.KeyIDKey, kid))
		return k
	}

	_, err := jws.NewKeySet([]jws.Key{{ID: "es-new", Algorithm: jwa.ES512, Key: withKid(t, "es-old")}})
	assert.ErrorIs(t, err, jws.ErrKeyMismatch)

	for _, kid := range []string{"es-new", ""} {
		_, err := jws.NewKeySet([]jws.Key{{ID: "es-new", Algorithm: jwa.ES512, Key: withKid(t, kid)}})
		assert.NoError(t, err, "jwk.Key kid %q", kid)
	}
}

func Test_NewKeySet_Invalid(t *testing.T) {
	f := newKeyFixture(t)
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	mldsa44, err := jws.GenerateKey(jws.MLDSA44)
	require.NoError(t, err)

	tests := []struct {
		name string
		keys []jws.Key
		opts []jws.KeySetOption
		want error
	}{
		{name: "empty", keys: nil, want: jws.ErrInvalidKeySet},
		{name: "empty kid", keys: []jws.Key{{Algorithm: jws.MLDSA65, Key: f.mldsa65}}, want: jws.ErrInvalidKeySet},
		{name: "duplicate kid", keys: []jws.Key{
			{ID: "a", Algorithm: jws.MLDSA65, Key: f.mldsa65},
			{ID: "a", Algorithm: jws.MLDSA87, Key: f.mldsa87},
		}, want: jws.ErrInvalidKeySet},
		{name: "nil key", keys: []jws.Key{{ID: "a", Algorithm: jws.MLDSA65}}, want: jws.ErrUnsupportedKey},
		{name: "symmetric algorithm", keys: []jws.Key{{ID: "a", Algorithm: jwa.HS512, Key: []byte("secret")}}, want: jws.ErrUnsupportedAlgorithm},
		{name: "none algorithm", keys: []jws.Key{{ID: "a", Algorithm: jwa.NoSignature, Key: f.mldsa65}}, want: jws.ErrUnsupportedAlgorithm},
		{name: "P-256 key for ES512", keys: []jws.Key{{ID: "a", Algorithm: jwa.ES512, Key: &p256.PublicKey}}, want: jws.ErrKeyMismatch},
		{name: "ML-DSA key for ES512", keys: []jws.Key{{ID: "a", Algorithm: jwa.ES512, Key: f.mldsa65}}, want: jws.ErrUnsupportedKey},
		{name: "EC key for ML-DSA", keys: []jws.Key{{ID: "a", Algorithm: jws.MLDSA65, Key: f.es512}}, want: jws.ErrUnsupportedKey},
		{name: "ML-DSA-44 key for ML-DSA-65", keys: []jws.Key{{ID: "a", Algorithm: jws.MLDSA65, Key: mldsa44}}, want: jws.ErrKeyMismatch},
		{name: "EC key with no point", keys: []jws.Key{{ID: "a", Algorithm: jwa.ES512, Key: &ecdsa.PublicKey{Curve: elliptic.P521()}}}, want: jws.ErrUnsupportedKey},
		{name: "EC point not on the curve", keys: []jws.Key{{ID: "a", Algorithm: jwa.ES512, Key: offCurve(f.es512)}}, want: jws.ErrUnsupportedKey},
		{name: "jwk.Key with another alg", keys: []jws.Key{{ID: "a", Algorithm: jwa.ES512, Key: jwkWithAlg(t, f.es512, jwa.ES256)}}, want: jws.ErrKeyMismatch},
		{name: "default kid not in set", keys: []jws.Key{{ID: "a", Algorithm: jws.MLDSA65, Key: f.mldsa65}},
			opts: []jws.KeySetOption{jws.WithDefaultKeyID("b")}, want: jws.ErrInvalidKeySet},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := jws.NewKeySet(tt.keys, tt.opts...)
			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func Test_Sign_Invalid(t *testing.T) {
	f := newKeyFixture(t)
	tok := newToken(t, time.Now().Add(time.Minute))

	_, err := jws.SignJWT(tok, jws.Key{Algorithm: jws.MLDSA65, Key: f.mldsa65})
	assert.ErrorIs(t, err, jws.ErrMissingKeyID)

	_, err = jws.Sign([]byte("x"), jws.Key{Algorithm: jws.MLDSA65, Key: f.mldsa65})
	assert.ErrorIs(t, err, jws.ErrMissingKeyID)

	_, err = jws.SignJWT(tok, jws.Key{ID: "a", Algorithm: jws.MLDSA65, Key: f.mldsa65.PublicKey()})
	assert.Error(t, err)

	_, err = jws.SignJWT(tok, jws.Key{ID: "a", Algorithm: jws.MLDSA87, Key: f.mldsa65})
	assert.ErrorIs(t, err, jws.ErrKeyMismatch)
}

// Test_Sign_JWKKeyID pins that the token carries Key.ID as its kid: jwx would
// put a jwk.Key's own kid in the header instead, so a different one fails.
func Test_Sign_JWKKeyID(t *testing.T) {
	f := newKeyFixture(t)
	tok := newToken(t, time.Now().Add(time.Minute))
	withKid := func(t *testing.T, kid string) jwk.Key {
		t.Helper()
		k, err := jwk.FromRaw(f.es512)
		require.NoError(t, err)
		require.NoError(t, k.Set(jwk.KeyIDKey, kid))
		return k
	}

	t.Run("a different kid is refused", func(t *testing.T) {
		key := jws.Key{ID: "es-1", Algorithm: jwa.ES512, Key: withKid(t, "es-2")}

		_, err := jws.SignJWT(tok, key)
		assert.ErrorIs(t, err, jws.ErrKeyMismatch, "SignJWT")
		_, err = jws.Sign([]byte("x"), key)
		assert.ErrorIs(t, err, jws.ErrKeyMismatch, "Sign")
	})

	t.Run("the same kid or none signs with Key.ID", func(t *testing.T) {
		for _, kid := range []string{"es-1", ""} {
			signed, err := jws.SignJWT(tok, jws.Key{ID: "es-1", Algorithm: jwa.ES512, Key: withKid(t, kid)})
			require.NoError(t, err, kid)

			msg, err := jwxjws.Parse(signed)
			require.NoError(t, err)
			assert.Equal(t, "es-1", msg.Signatures()[0].ProtectedHeaders().KeyID(), kid)
		}
	})
}

// signWithKid signs tok with any jwx algorithm and sets the kid header, so tests
// can build tokens the helpers in this package refuse to make.
func signWithKid(tok jwt.Token, alg jwa.SignatureAlgorithm, key any, kid string) ([]byte, error) {
	hdrs := jwxjws.NewHeaders()
	if err := hdrs.Set(jwxjws.KeyIDKey, kid); err != nil {
		return nil, err
	}
	return jwt.Sign(tok, jwt.WithKey(alg, key, jwxjws.WithProtectedHeaders(hdrs)))
}

// spliceClaims returns signed with its claims replaced by other's claims.
func spliceClaims(t *testing.T, signed, other []byte) []byte {
	t.Helper()

	a, b := splitCompact(t, signed), splitCompact(t, other)
	return []byte(a[0] + "." + b[1] + "." + a[2])
}

func Test_KeySet_EmptyKidHeader(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t, jws.WithDefaultKeyID("es-1"))

	// A kid header that is present but empty is not the same as no kid.
	signed, err := signWithKid(newToken(t, time.Now().Add(time.Minute)), jwa.ES512, f.es512, "")
	require.NoError(t, err)
	_, err = set.ParseJWT(signed, parseOpts()...)
	assert.ErrorIs(t, err, jws.ErrUnknownKeyID)
}

func Test_KeySet_RefusesJSONSerialization(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)

	// The same valid signature, re-encoded as general JWS JSON.
	msg, err := jwxjws.Parse(signed)
	require.NoError(t, err)
	asJSON, err := json.Marshal(msg)
	require.NoError(t, err)

	_, err = set.ParseJWT(asJSON, parseOpts()...)
	assert.ErrorIs(t, err, jws.ErrInvalidToken)

	_, err = set.Verify(asJSON)
	assert.Error(t, err)
}

func Test_KeySet_ParseJWT_Type(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t, jws.WithDefaultKeyID("es-1"))
	claims, err := json.Marshal(newToken(t, time.Now().Add(time.Minute)))
	require.NoError(t, err)

	t.Run("kid token without typ is refused", func(t *testing.T) {
		// A raw JWS whose payload happens to look like claims, such as a signed webhook body.
		signed, err := jws.Sign(claims, jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
		require.NoError(t, err)

		_, err = set.ParseJWT(signed, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrInvalidToken)
	})

	t.Run("typ other than JWT is refused", func(t *testing.T) {
		signed, err := signWithHeaders(claims, jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": "webhook+jws"})
		require.NoError(t, err)

		_, err = set.ParseJWT(signed, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrInvalidToken)
	})

	t.Run("typ is case-insensitive and may carry the application prefix", func(t *testing.T) {
		for _, typ := range []string{"jwt", "application/jwt"} {
			signed, err := signWithHeaders(claims, jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": typ})
			require.NoError(t, err)

			_, err = set.ParseJWT(signed, parseOpts()...)
			assert.NoError(t, err, typ)
		}
	})

	t.Run("legacy token without kid or typ uses the default key", func(t *testing.T) {
		signed, err := jwxjws.Sign(claims, jwxjws.WithKey(jwa.ES512, f.es512))
		require.NoError(t, err)

		_, err = set.ParseJWT(signed, parseOpts()...)
		assert.NoError(t, err)
	})

	t.Run("token without kid but with a typ other than JWT is refused", func(t *testing.T) {
		signed, err := signWithHeaders(claims, jwa.ES512, f.es512, map[string]string{"typ": "webhook+jws"})
		require.NoError(t, err)

		_, err = set.ParseJWT(signed, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrInvalidToken)
	})
}

// Test_KeySet_ECDSACurves pins the curve each ES algorithm needs: a key on
// that curve signs and verifies, and a key on another curve is refused.
func Test_KeySet_ECDSACurves(t *testing.T) {
	curves := map[jwa.SignatureAlgorithm]elliptic.Curve{
		jwa.ES256: elliptic.P256(),
		jwa.ES384: elliptic.P384(),
		jwa.ES512: elliptic.P521(),
	}
	keys := make(map[jwa.SignatureAlgorithm]*ecdsa.PrivateKey, len(curves))
	for alg, curve := range curves {
		key, err := ecdsa.GenerateKey(curve, rand.Reader)
		require.NoError(t, err)
		keys[alg] = key
	}

	for alg, key := range keys {
		t.Run(alg.String()+" round trip", func(t *testing.T) {
			set, err := jws.NewKeySet([]jws.Key{{ID: "ec", Algorithm: alg, Key: &key.PublicKey}})
			require.NoError(t, err)
			signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "ec", Algorithm: alg, Key: key})
			require.NoError(t, err)

			_, err = set.ParseJWT(signed, parseOpts()...)
			assert.NoError(t, err)
		})
		for otherAlg, other := range keys {
			if otherAlg == alg {
				continue
			}
			t.Run(alg.String()+" with a "+otherAlg.String()+" curve", func(t *testing.T) {
				_, err := jws.NewKeySet([]jws.Key{{ID: "ec", Algorithm: alg, Key: &other.PublicKey}})
				assert.ErrorIs(t, err, jws.ErrKeyMismatch)
			})
		}
	}
}

// signWithHeaders signs payload as a compact JWS with the given protected headers.
func signWithHeaders(payload []byte, alg jwa.SignatureAlgorithm, key any, headers map[string]string) ([]byte, error) {
	hdrs := jwxjws.NewHeaders()
	for k, v := range headers {
		if err := hdrs.Set(k, v); err != nil {
			return nil, err
		}
	}
	return jwxjws.Sign(payload, jwxjws.WithKey(alg, key, jwxjws.WithProtectedHeaders(hdrs)))
}

// offCurve returns a copy of key's public key moved off its curve.
func offCurve(key *ecdsa.PrivateKey) *ecdsa.PublicKey {
	y := new(big.Int).Add(key.Y, big.NewInt(1))
	return &ecdsa.PublicKey{Curve: key.Curve, X: key.X, Y: y}
}

// jwkWithAlg wraps key's public key in a jwk.Key whose own alg is alg.
func jwkWithAlg(t *testing.T, key *ecdsa.PrivateKey, alg jwa.SignatureAlgorithm) jwk.Key {
	t.Helper()

	k, err := jwk.FromRaw(&key.PublicKey)
	require.NoError(t, err)
	require.NoError(t, k.Set(jwk.AlgorithmKey, alg))
	return k
}

// Test_Sign_RefusesKeysAKeySetRefuses pins that Sign and SignJWT make the same
// key check as NewKeySet, so nothing signs a token every KeySet refuses.
func Test_Sign_RefusesKeysAKeySetRefuses(t *testing.T) {
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)

	tests := []struct {
		name string
		key  jws.Key
		want error
	}{
		{name: "P-384 key labelled ES256", key: jws.Key{ID: "a", Algorithm: jwa.ES256, Key: p384}, want: jws.ErrKeyMismatch},
		{name: "HS256 secret", key: jws.Key{ID: "a", Algorithm: jwa.HS256, Key: []byte("secret")}, want: jws.ErrUnsupportedAlgorithm},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := jws.Sign([]byte("payload"), tt.key)
			assert.ErrorIs(t, err, tt.want, "Sign")
			_, err = jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), tt.key)
			assert.ErrorIs(t, err, tt.want, "SignJWT")
		})
	}
}

// Test_KeySet_Verify_RefusesJWT pins that Verify refuses a token typed as a
// JWT, so an access token cannot pass as a signed body when one KeySet serves
// both (RFC 8725, section 3.11). A JWT goes through ParseJWT.
func Test_KeySet_Verify_RefusesJWT(t *testing.T) {
	f := newKeyFixture(t)
	set := f.keySet(t)

	signed, err := jws.SignJWT(newToken(t, time.Now().Add(time.Minute)), jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: f.mldsa65})
	require.NoError(t, err)
	_, err = set.Verify(signed)
	assert.ErrorIs(t, err, jws.ErrInvalidToken, "SignJWT token")

	typed, err := signWithHeaders([]byte("body"), jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": "application/jwt"})
	require.NoError(t, err)
	_, err = set.Verify(typed)
	assert.ErrorIs(t, err, jws.ErrInvalidToken, "typ application/jwt")

	for _, typ := range []string{"at+jwt", "secevent+JWT"} {
		explicit, err := signWithHeaders([]byte(`{"sub":"x"}`), jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": typ})
		require.NoError(t, err)
		_, err = set.Verify(explicit)
		assert.ErrorIs(t, err, jws.ErrInvalidToken, "typ %s", typ)
	}

	other, err := signWithHeaders([]byte("body"), jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": "example+jws"})
	require.NoError(t, err)
	payload, err := set.Verify(other)
	require.NoError(t, err, "another typ")
	assert.Equal(t, []byte("body"), payload)
}

// Test_Guards pins guards that no other test reaches: each case fails if its
// guard is removed (a nil key would panic instead of returning an error).
func Test_Guards(t *testing.T) {
	f := newKeyFixture(t)

	t.Run("plain jwx signing with a zero ML-DSA key", func(t *testing.T) {
		_, err := jwxjws.Sign([]byte("x"), jwxjws.WithKey(jws.MLDSA65, &mldsa.PrivateKey{}))
		assert.ErrorIs(t, err, jws.ErrUnsupportedKey)
	})

	t.Run("key set with a typed-nil ML-DSA public key", func(t *testing.T) {
		_, err := jws.NewKeySet([]jws.Key{{ID: "a", Algorithm: jws.MLDSA65, Key: (*mldsa.PublicKey)(nil)}})
		assert.ErrorIs(t, err, jws.ErrUnsupportedKey)
	})

	t.Run("JWK priv with a padding bit set", func(t *testing.T) {
		priv, err := jws.NewPrivateJWK("k", f.mldsa65)
		require.NoError(t, err)
		data, err := json.Marshal(priv)
		require.NoError(t, err)
		var fields map[string]string
		require.NoError(t, json.Unmarshal(data, &fields))
		fields["priv"] = withPaddingBitSet(t, fields["priv"])
		data, err = json.Marshal(fields)
		require.NoError(t, err)

		parsed, err := jws.ParseJWK(data)
		if err == nil {
			_, err = parsed.PrivateKey()
		}
		assert.ErrorIs(t, err, jws.ErrInvalidJWK)
	})

	t.Run("JWT with a null payload", func(t *testing.T) {
		signed, err := signWithHeaders([]byte("null"), jws.MLDSA65, f.mldsa65, map[string]string{"kid": "pq-1", "typ": "JWT"})
		require.NoError(t, err)
		_, err = f.keySet(t).ParseJWT(signed, parseOpts()...)
		assert.ErrorIs(t, err, jws.ErrInvalidToken)
	})
}
