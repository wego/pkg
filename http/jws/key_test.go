package jws_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wego/pkg/http/jws"
)

// Test_Key_RedactsPrivateKeyEverywhere pins that a signing Key keeps its
// private key out of every fmt verb, slog handlers and json.Marshal, for an
// ECDSA key, an ML-DSA key and a jwk.Key holding an ECDSA key.
func Test_Key_RedactsPrivateKeyEverywhere(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)
	ml, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	ecJWK, err := jwk.FromRaw(ec)
	require.NoError(t, err)

	ecSecrets := []string{ec.D.String(), ec.D.Text(16), b64(ec.D.FillBytes(make([]byte, 66)))}
	mlSeed := ml.Bytes()
	mlSecrets := []string{b64(mlSeed), hex.EncodeToString(mlSeed), fmt.Sprint(mlSeed)}

	for name, tc := range map[string]struct {
		key     jws.Key
		secrets []string
	}{
		"ECDSA":   {jws.Key{ID: "ec-1", Algorithm: jwa.ES512, Key: ec}, ecSecrets},
		"ML-DSA":  {jws.Key{ID: "pq-1", Algorithm: jws.MLDSA65, Key: ml}, mlSecrets},
		"jwk.Key": {jws.Key{ID: "ec-2", Algorithm: jwa.ES512, Key: ecJWK}, ecSecrets},
	} {
		t.Run(name, func(t *testing.T) {
			leaks := func(out string) bool {
				for _, s := range tc.secrets {
					if strings.Contains(out, s) {
						return true
					}
				}
				return false
			}

			for _, format := range []string{"%v", "%+v", "%#v", "%s", "%d", "%x", "%q"} {
				out := fmt.Sprintf(format, tc.key)
				assert.False(t, leaks(out), "direct %s: %s", format, out)
				assert.Contains(t, out, tc.key.ID, "direct %s", format)
				assert.False(t, leaks(fmt.Sprintf(format, &tc.key)), "pointer %s", format)
			}

			for handler, newHandler := range map[string]func(*bytes.Buffer) slog.Handler{
				"json": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
				"text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
			} {
				var out bytes.Buffer
				slog.New(newHandler(&out)).Info("signing key", "key", tc.key)
				assert.False(t, leaks(out.String()), "slog %s handler: %s", handler, out.String())
				assert.Contains(t, out.String(), tc.key.ID, "slog %s handler", handler)
			}

			data, err := json.Marshal(tc.key)
			require.NoError(t, err)
			assert.False(t, leaks(string(data)), "json.Marshal: %s", data)
			assert.JSONEq(t, `{"kid":"`+tc.key.ID+`","alg":"`+tc.key.Algorithm.String()+`","private":true}`, string(data))
			assert.Equal(t, fmt.Sprintf("Key{kid:%q alg:%s private:true}", tc.key.ID, tc.key.Algorithm), fmt.Sprint(tc.key))
		})
	}
}

// Test_Sign_RefusesPublicKey pins that Sign and SignJWT fail with
// ErrUnsupportedKey for a public key, which a KeySet accepts but nothing can
// sign with, for both key families and for a jwk.Key holding one.
func Test_Sign_RefusesPublicKey(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)
	ml, err := jws.GenerateKey(jws.MLDSA65)
	require.NoError(t, err)
	ecPubJWK, err := jwk.FromRaw(&ec.PublicKey)
	require.NoError(t, err)
	tok := newToken(t, time.Now().Add(time.Minute))

	for name, key := range map[string]jws.Key{
		"ECDSA public key":          {ID: "ec-1", Algorithm: jwa.ES512, Key: &ec.PublicKey},
		"ML-DSA public key":         {ID: "pq-1", Algorithm: jws.MLDSA65, Key: ml.PublicKey()},
		"jwk.Key with a public key": {ID: "ec-2", Algorithm: jwa.ES512, Key: ecPubJWK},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := jws.Sign([]byte(`{"body":"signed"}`), key)
			assert.ErrorIs(t, err, jws.ErrUnsupportedKey, "Sign")
			_, err = jws.SignJWT(tok, key)
			assert.ErrorIs(t, err, jws.ErrUnsupportedKey, "SignJWT")

			// The redacted forms must report a public key as not private.
			want := fmt.Sprintf("Key{kid:%q alg:%s private:false}", key.ID, key.Algorithm)
			assert.Equal(t, want, fmt.Sprint(key))
			data, err := json.Marshal(key)
			require.NoError(t, err)
			assert.JSONEq(t, `{"kid":"`+key.ID+`","alg":"`+key.Algorithm.String()+`","private":false}`, string(data))
			var out bytes.Buffer
			slog.New(slog.NewTextHandler(&out, nil)).Info("verification key", "key", key)
			assert.Contains(t, out.String(), "key.alg="+key.Algorithm.String()+" key.private=false")
		})
	}
}
