package envelope

import (
	"crypto/hpke"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Info_Layout(t *testing.T) {
	keyID := KeyID{1, 2, 3, 4, 5, 6, 7, 8}

	got := info(keyID)

	want := append([]byte("wego-card-envelope"), 0x20, 1, 2, 3, 4, 5, 6, 7, 8)
	assert.Equal(t, want, got)
}

// Test_Info_BindsKeyID proves the HPKE info input carries the key ID: the same
// enc || ct does not open under the info of another key ID, even with the right
// private key, so a header rewritten to another key ID cannot decrypt.
func Test_Info_BindsKeyID(t *testing.T) {
	priv, err := GenerateKey()
	require.NoError(t, err)

	ciphertext, err := Encrypt([]byte("4111111111111111"), priv.PublicKey())
	require.NoError(t, err)
	body := ciphertext[headerSize:]

	plaintext, err := hpke.Open(priv.s.sk, hpke.HKDFSHA384(), hpke.AES256GCM(), info(priv.KeyID()), body)
	require.NoError(t, err)
	assert.Equal(t, "4111111111111111", string(plaintext))

	other := priv.KeyID()
	other[0] ^= 0x01
	_, err = hpke.Open(priv.s.sk, hpke.HKDFSHA384(), hpke.AES256GCM(), info(other), body)
	assert.Error(t, err)
}
