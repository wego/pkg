package jws_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wego/pkg/http/jws"
)

// rfc9964Example is one JOSE example from RFC 9964, Appendix A.1: a private
// AKP JWK and a compact JWS signed with it.
type rfc9964Example struct {
	JWK json.RawMessage `json:"jwk"`
	JWS string          `json:"jws"`
}

func loadRFC9964Examples(t *testing.T) []rfc9964Example {
	t.Helper()

	raw, err := os.ReadFile("testdata/rfc9964-jose-examples.json")
	require.NoError(t, err)
	var examples []rfc9964Example
	require.NoError(t, json.Unmarshal(raw, &examples))
	require.Len(t, examples, 3, "ML-DSA-44, ML-DSA-65 and ML-DSA-87")
	return examples
}

// Test_RFC9964_Examples pins interoperability with the published examples:
// the JWK "priv" is the seed that derives "pub", the "pub" encoding is strict
// base64url, and the example JWS verifies with the empty ML-DSA context.
func Test_RFC9964_Examples(t *testing.T) {
	for _, ex := range loadRFC9964Examples(t) {
		key, err := jws.ParseJWK(ex.JWK)
		require.NoError(t, err)

		t.Run(key.Algorithm.String(), func(t *testing.T) {
			priv, err := key.PrivateKey()
			require.NoError(t, err, "priv must be the seed of pub")
			assert.Equal(t, make([]byte, 32), priv.Bytes(), "the examples use the all-zero seed")

			pub, err := key.PublicKey()
			require.NoError(t, err)
			set, err := jws.NewKeySet([]jws.Key{{ID: key.KeyID, Algorithm: key.Algorithm, Key: pub}})
			require.NoError(t, err)

			payload, err := set.Verify([]byte(ex.JWS))
			require.NoError(t, err)
			want, err := base64.RawURLEncoding.DecodeString(strings.Split(ex.JWS, ".")[1])
			require.NoError(t, err)
			assert.Equal(t, want, payload)

			// A trailing character with non-zero padding bits decodes to the
			// same bytes under lenient base64, so only strict decoding refuses it.
			if len(pub.Bytes())%3 != 0 {
				var members map[string]any
				require.NoError(t, json.Unmarshal(ex.JWK, &members))
				members["pub"] = withPaddingBitSet(t, members["pub"].(string))
				delete(members, "priv")
				lenient, err := json.Marshal(members)
				require.NoError(t, err)

				_, err = jws.ParseJWK(lenient)
				assert.ErrorIs(t, err, jws.ErrInvalidJWK)
			}
		})
	}
}

// withPaddingBitSet sets the lowest bit of the last base64url character, which
// is a padding bit when the encoded length is not a multiple of 3 bytes.
func withPaddingBitSet(t *testing.T, s string) string {
	t.Helper()

	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	i := strings.IndexByte(alphabet, s[len(s)-1])
	require.GreaterOrEqual(t, i, 0)
	require.Zero(t, i&1, "the published encoding has zero padding bits")
	return s[:len(s)-1] + string(alphabet[i|1])
}
