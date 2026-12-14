package jws_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func b64(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// flipSignatureBit flips one bit in the signature part of a compact JWS.
func flipSignatureBit(t *testing.T, compact []byte) []byte {
	t.Helper()

	parts := strings.Split(string(compact), ".")
	require.Len(t, parts, 3)

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	sig[len(sig)/2] ^= 0x01
	parts[2] = b64(sig)

	return []byte(strings.Join(parts, "."))
}

func splitCompact(t *testing.T, compact []byte) []string {
	t.Helper()

	parts := strings.Split(string(compact), ".")
	require.Len(t, parts, 3)
	return parts
}
