package jws_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wego/pkg/http/jws"
)

func Test_PublicJWK_Shape(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)

	jwk, err := jws.NewPublicJWK("pq-2026", key.PublicKey())
	require.NoError(t, err)

	raw, err := json.Marshal(jwk)
	require.NoError(t, err)

	var fields map[string]string
	require.NoError(t, json.Unmarshal(raw, &fields))
	assert.Equal(t, map[string]string{
		"kty": "AKP",
		"alg": "ML-DSA-65",
		"kid": "pq-2026",
		"pub": b64(key.PublicKey().Bytes()),
	}, fields)
}

func Test_PublicJWK_RoundTrip(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA44)
	require.NoError(t, err)

	jwk, err := jws.NewPublicJWK("k1", key.PublicKey())
	require.NoError(t, err)
	raw, err := json.Marshal(jwk)
	require.NoError(t, err)

	parsed, err := jws.ParseJWK(raw)
	require.NoError(t, err)
	assert.Equal(t, "k1", parsed.KeyID)
	assert.Equal(t, jws.MLDSA44, parsed.Algorithm)

	pub, err := parsed.PublicKey()
	require.NoError(t, err)
	assert.True(t, key.PublicKey().Equal(pub))

	_, err = parsed.PrivateKey()
	assert.ErrorIs(t, err, jws.ErrNoPrivateKey)
}

func Test_PrivateJWK_RoundTrip(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA87)
	require.NoError(t, err)

	jwk, err := jws.NewPrivateJWK("k2", key)
	require.NoError(t, err)
	assert.True(t, jwk.HasPrivateKey())
	var members map[string]string
	encoded, err := json.Marshal(jwk)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(encoded, &members))
	assert.Equal(t, b64(key.Bytes()), members["priv"], "priv is the 32-byte seed")

	raw, err := json.Marshal(jwk)
	require.NoError(t, err)
	parsed, err := jws.ParseJWK(raw)
	require.NoError(t, err)

	priv, err := parsed.PrivateKey()
	require.NoError(t, err)
	assert.True(t, key.Equal(priv))

	pub, err := parsed.PublicKey()
	require.NoError(t, err)
	assert.True(t, key.PublicKey().Equal(pub))

	public := parsed.Public()
	assert.False(t, public.HasPrivateKey())
	assert.True(t, parsed.HasPrivateKey(), "Public leaves the original private")
	assert.Equal(t, parsed.Public().Pub, jwk.Pub)
}

func Test_JWK_String_RedactsPrivateKey(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)

	jwk, err := jws.NewPrivateJWK("k3", key)
	require.NoError(t, err)

	seed := b64(key.Bytes())
	for _, format := range []string{"%v", "%+v", "%s", "%#v"} {
		out := fmt.Sprintf(format, jwk)
		assert.NotContains(t, out, seed, format)
		assert.Contains(t, out, "k3", format)
	}
}

// Test_JWK_RedactsPrivateKeyEverywhere pins that the seed stays out of every
// fmt verb, out of a struct that holds the JWK in an unexported field (where
// fmt cannot call its methods), and out of slog handlers.
func Test_JWK_RedactsPrivateKeyEverywhere(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	jwk, err := jws.NewPrivateJWK("k4", key)
	require.NoError(t, err)
	seed := b64(key.Bytes())
	leaks := func(out string) bool {
		return strings.Contains(out, seed) || strings.Contains(out, hex.EncodeToString([]byte(seed)))
	}

	type holder struct {
		name string
		key  jws.JWK
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%d", "%x", "%q"} {
		assert.False(t, leaks(fmt.Sprintf(format, jwk)), "direct %s", format)
		assert.False(t, leaks(fmt.Sprintf(format, holder{name: "h", key: jwk})), "unexported field %s", format)
		assert.False(t, leaks(fmt.Sprintf(format, &jwk)), "pointer %s", format)
	}

	for name, newHandler := range map[string]func(*bytes.Buffer) slog.Handler{
		"json": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
		"text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
	} {
		var out bytes.Buffer
		slog.New(newHandler(&out)).Info("key loaded", "jwk", jwk)
		assert.False(t, leaks(out.String()), "slog %s handler: %s", name, out.String())
		assert.Contains(t, out.String(), "k4", "slog %s handler", name)
	}
}

// Test_JWK_UnmarshalJSON_Resets pins that decoding into a JWK that already
// holds a key leaves nothing of the old key, so a reloaded config cannot put
// a new key under an old kid.
func Test_JWK_UnmarshalJSON_Resets(t *testing.T) {
	oldKey, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	newKey, err := jws.GenerateKey(jws.MLDSA44)
	require.NoError(t, err)
	jwk, err := jws.NewPrivateJWK("old-kid", oldKey)
	require.NoError(t, err)

	doc := fmt.Sprintf(`{"alg":"ML-DSA-44","pub":%q}`, b64(newKey.PublicKey().Bytes()))
	require.NoError(t, json.Unmarshal([]byte(doc), &jwk))

	assert.Empty(t, jwk.KeyType, "kty")
	assert.Empty(t, jwk.KeyID, "kid")
	assert.Equal(t, jws.MLDSA44, jwk.Algorithm)
	assert.Equal(t, b64(newKey.PublicKey().Bytes()), jwk.Pub)
	assert.False(t, jwk.HasPrivateKey())
}

func Test_ParseJWK_Invalid(t *testing.T) {
	key, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	other, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)

	pub := b64(key.PublicKey().Bytes())
	seed := b64(key.Bytes())

	tests := []struct {
		name string
		json string
	}{
		{"not json", `{`},
		{"wrong kty", fmt.Sprintf(`{"kty":"EC","alg":"ML-DSA-65","pub":%q}`, pub)},
		{"missing alg", fmt.Sprintf(`{"kty":"AKP","pub":%q}`, pub)},
		{"non ML-DSA alg", fmt.Sprintf(`{"kty":"AKP","alg":"ES512","pub":%q}`, pub)},
		{"missing pub", fmt.Sprintf(`{"kty":"AKP","alg":"ML-DSA-65","priv":%q}`, seed)},
		{"padded base64", fmt.Sprintf(`{"kty":"AKP","alg":"ML-DSA-65","pub":%q}`, pub+"=")},
		{"member names are case-sensitive", fmt.Sprintf(`{"KTY":"AKP","ALG":"ML-DSA-65","PUB":%q}`, pub)},
		{"standard base64", `{"kty":"AKP","alg":"ML-DSA-65","pub":"+/+/"}`},
		{"pub for another parameter set", fmt.Sprintf(`{"kty":"AKP","alg":"ML-DSA-44","pub":%q}`, pub)},
		{"empty priv", fmt.Sprintf(`{"kty":"AKP","alg":"ML-DSA-65","pub":%q,"priv":""}`, pub)},
		{"short seed", fmt.Sprintf(`{"kty":"AKP","alg":"ML-DSA-65","pub":%q,"priv":%q}`, pub, b64(key.Bytes()[:16]))},
		{"pub does not match priv", fmt.Sprintf(`{"kty":"AKP","alg":"ML-DSA-65","pub":%q,"priv":%q}`, b64(other.PublicKey().Bytes()), seed)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := jws.ParseJWK([]byte(tt.json))
			assert.Error(t, err)
		})
	}
}
