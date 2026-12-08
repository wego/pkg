package jws_test

import (
	"encoding/json"
	"fmt"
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
	assert.Equal(t, b64(key.Bytes()), jwk.Priv, "priv is the 32-byte seed")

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
	assert.Empty(t, public.Priv)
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
