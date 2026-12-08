package envelope_test

import (
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wego/pkg/encryption/ecies"
	"github.com/wego/pkg/encryption/envelope"
)

const testCardNumber = "4111111111111111"

func newKey(t *testing.T) *envelope.PrivateKey {
	t.Helper()
	priv, err := envelope.GenerateKey()
	require.NoError(t, err)
	return priv
}

func Test_Encrypt_Decrypt_RoundTrip(t *testing.T) {
	priv := newKey(t)

	for _, plaintext := range [][]byte{
		[]byte(testCardNumber),
		[]byte("123"),
		{},
		make([]byte, 4096),
	} {
		ciphertext, err := envelope.Encrypt(plaintext, priv.PublicKey())
		require.NoError(t, err)

		decrypted, err := envelope.Decrypt(ciphertext, priv)
		require.NoError(t, err)
		assert.Equal(t, string(plaintext), string(decrypted))
	}
}

func Test_Encrypt_Layout(t *testing.T) {
	priv := newKey(t)
	pub := priv.PublicKey()

	ciphertext, err := envelope.Encrypt([]byte(testCardNumber), pub)
	require.NoError(t, err)

	keyID := pub.KeyID()
	assert.Equal(t, byte(0x20), ciphertext[0], "version byte")
	assert.Equal(t, keyID[:], ciphertext[1:9], "key ID")
	assert.Len(t, ciphertext, 1+envelope.KeyIDSize+envelope.EncapsulatedKeySize+len(testCardNumber)+16)
	assert.Equal(t, envelope.Overhead, len(ciphertext)-len(testCardNumber))
}

func Test_Encrypt_IsRandomized(t *testing.T) {
	pub := newKey(t).PublicKey()

	c1, err := envelope.Encrypt([]byte(testCardNumber), pub)
	require.NoError(t, err)
	c2, err := envelope.Encrypt([]byte(testCardNumber), pub)
	require.NoError(t, err)

	assert.NotEqual(t, c1, c2)
}

func Test_Encrypt_NilKey(t *testing.T) {
	_, err := envelope.Encrypt([]byte(testCardNumber), nil)
	assert.ErrorIs(t, err, envelope.ErrInvalidKey)
}

func Test_Decrypt_NilKey(t *testing.T) {
	ciphertext, err := envelope.Encrypt([]byte(testCardNumber), newKey(t).PublicKey())
	require.NoError(t, err)

	_, err = envelope.Decrypt(ciphertext, nil)
	assert.ErrorIs(t, err, envelope.ErrInvalidKey)
}

func Test_Decrypt_Errors(t *testing.T) {
	priv := newKey(t)
	valid, err := envelope.Encrypt([]byte(testCardNumber), priv.PublicKey())
	require.NoError(t, err)

	mutate := func(f func(b []byte) []byte) []byte {
		b := append([]byte(nil), valid...)
		return f(b)
	}

	tests := []struct {
		name       string
		ciphertext []byte
		wantErr    error
	}{
		{name: "empty", ciphertext: nil, wantErr: envelope.ErrCiphertextTooShort},
		{name: "header only", ciphertext: valid[:9], wantErr: envelope.ErrCiphertextTooShort},
		{name: "one byte short", ciphertext: valid[:envelope.Overhead-1], wantErr: envelope.ErrCiphertextTooShort},
		{name: "v1 tag", ciphertext: mutate(func(b []byte) []byte { b[0] = 0x04; return b }), wantErr: envelope.ErrUnsupportedVersion},
		{name: "unknown tag", ciphertext: mutate(func(b []byte) []byte { b[0] = 0x21; return b }), wantErr: envelope.ErrUnsupportedVersion},
		{name: "other key ID", ciphertext: mutate(func(b []byte) []byte { b[1] ^= 0x01; return b }), wantErr: envelope.ErrKeyIDMismatch},
		{name: "tampered enc", ciphertext: mutate(func(b []byte) []byte { b[9] ^= 0x01; return b }), wantErr: envelope.ErrDecryptionFailed},
		{name: "tampered enc P-384 point", ciphertext: mutate(func(b []byte) []byte { b[9+envelope.EncapsulatedKeySize-1] ^= 0x01; return b }), wantErr: envelope.ErrDecryptionFailed},
		{name: "tampered AEAD ciphertext", ciphertext: mutate(func(b []byte) []byte { b[len(b)-17] ^= 0x01; return b }), wantErr: envelope.ErrDecryptionFailed},
		{name: "tampered AEAD tag", ciphertext: mutate(func(b []byte) []byte { b[len(b)-1] ^= 0x01; return b }), wantErr: envelope.ErrDecryptionFailed},
		{name: "truncated tag", ciphertext: mutate(func(b []byte) []byte { return b[:len(b)-1] }), wantErr: envelope.ErrDecryptionFailed},
		{name: "trailing byte", ciphertext: mutate(func(b []byte) []byte { return append(b, 0x00) }), wantErr: envelope.ErrDecryptionFailed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plaintext, err := envelope.Decrypt(tt.ciphertext, priv)
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Nil(t, plaintext)
		})
	}
}

func Test_Decrypt_WrongPrivateKey(t *testing.T) {
	ciphertext, err := envelope.Encrypt([]byte(testCardNumber), newKey(t).PublicKey())
	require.NoError(t, err)

	_, err = envelope.Decrypt(ciphertext, newKey(t))
	assert.ErrorIs(t, err, envelope.ErrKeyIDMismatch)
}

func Test_Decrypt_ErrorDoesNotEchoInput(t *testing.T) {
	priv := newKey(t)
	ciphertext, err := envelope.Encrypt([]byte(testCardNumber), priv.PublicKey())
	require.NoError(t, err)
	ciphertext[len(ciphertext)-1] ^= 0x01

	_, err = envelope.Decrypt(ciphertext, priv)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), testCardNumber)
	assert.NotContains(t, err.Error(), base64.StdEncoding.EncodeToString(ciphertext[len(ciphertext)-16:]))
}

func Test_Base64_RoundTrip(t *testing.T) {
	priv := newKey(t)

	encoded, err := envelope.EncryptToBase64([]byte(testCardNumber), priv.PublicKey())
	require.NoError(t, err)

	raw, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	assert.Equal(t, envelope.VersionV2, envelope.Detect(raw))

	decrypted, err := envelope.DecryptBase64(encoded, priv)
	require.NoError(t, err)
	assert.Equal(t, testCardNumber, string(decrypted))
}

func Test_DecryptBase64_InvalidBase64(t *testing.T) {
	_, err := envelope.DecryptBase64("not base64!", newKey(t))
	assert.ErrorIs(t, err, envelope.ErrInvalidEncoding)
}

func Test_EncryptToBase64_NilKey(t *testing.T) {
	_, err := envelope.EncryptToBase64([]byte(testCardNumber), nil)
	assert.ErrorIs(t, err, envelope.ErrInvalidKey)
}

func Test_Detect(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
		want  envelope.Version
	}{
		{name: "empty", input: nil, want: envelope.VersionUnknown},
		{name: "v1 uncompressed point", input: []byte{0x04, 0xff}, want: envelope.VersionV1},
		{name: "v2", input: []byte{0x20, 0x00}, want: envelope.VersionV2},
		{name: "compressed point 0x02", input: []byte{0x02}, want: envelope.VersionUnknown},
		{name: "compressed point 0x03", input: []byte{0x03}, want: envelope.VersionUnknown},
		{name: "zero", input: []byte{0x00}, want: envelope.VersionUnknown},
		{name: "future version", input: []byte{0x30}, want: envelope.VersionUnknown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, envelope.Detect(tt.input))
		})
	}
}

func Test_Detect_RealV1Ciphertext(t *testing.T) {
	v1Priv, err := ecies.GenerateKey(elliptic.P521())
	require.NoError(t, err)
	v1, err := ecies.Encrypt([]byte(testCardNumber), v1Priv.Pub, nil, nil)
	require.NoError(t, err)

	assert.Equal(t, envelope.VersionV1, envelope.Detect(v1))

	_, err = envelope.Decrypt(v1, newKey(t))
	assert.ErrorIs(t, err, envelope.ErrUnsupportedVersion)
}

func Test_Version_String(t *testing.T) {
	assert.Equal(t, "v1", envelope.VersionV1.String())
	assert.Equal(t, "v2", envelope.VersionV2.String())
	assert.Equal(t, "unknown", envelope.VersionUnknown.String())
	assert.Equal(t, "unknown", envelope.Version(9).String())
}

func Test_ParseKeyID(t *testing.T) {
	pub := newKey(t).PublicKey()
	ciphertext, err := envelope.Encrypt([]byte(testCardNumber), pub)
	require.NoError(t, err)

	keyID, err := envelope.ParseKeyID(ciphertext)
	require.NoError(t, err)
	assert.Equal(t, pub.KeyID(), keyID)

	_, err = envelope.ParseKeyID(ciphertext[:5])
	assert.ErrorIs(t, err, envelope.ErrCiphertextTooShort)

	ciphertext[0] = 0x04
	_, err = envelope.ParseKeyID(ciphertext)
	assert.ErrorIs(t, err, envelope.ErrUnsupportedVersion)
}

func Test_KeyID_IsPublicKeyFingerprint(t *testing.T) {
	pub := newKey(t).PublicKey()

	sum := sha256.Sum256(pub.Bytes())
	keyID := pub.KeyID()
	assert.Equal(t, sum[:envelope.KeyIDSize], keyID[:])
	assert.Equal(t, 16, len(keyID.String()))
}

func Test_PrivateKey_SerializeAndParse(t *testing.T) {
	priv := newKey(t)

	raw := priv.Bytes()
	assert.Len(t, raw, envelope.PrivateKeySize)

	parsed, err := envelope.ParsePrivateKey(raw)
	require.NoError(t, err)
	assert.Equal(t, priv.PublicKey().Bytes(), parsed.PublicKey().Bytes())
	assert.Equal(t, priv.KeyID(), parsed.KeyID())

	fromBase64, err := envelope.PrivateKeyFromBase64(priv.Base64())
	require.NoError(t, err)
	assert.Equal(t, priv.KeyID(), fromBase64.KeyID())

	// mutating the returned slice must not change the key
	raw[0] ^= 0xff
	assert.NotEqual(t, raw, priv.Bytes())
}

func Test_PublicKey_SerializeAndParse(t *testing.T) {
	pub := newKey(t).PublicKey()

	raw := pub.Bytes()
	assert.Len(t, raw, envelope.PublicKeySize)

	parsed, err := envelope.ParsePublicKey(raw)
	require.NoError(t, err)
	assert.Equal(t, pub.KeyID(), parsed.KeyID())

	fromBase64, err := envelope.PublicKeyFromBase64(pub.Base64())
	require.NoError(t, err)
	assert.Equal(t, raw, fromBase64.Bytes())
}

func Test_ParseKeys_Errors(t *testing.T) {
	pub := newKey(t).PublicKey().Bytes()

	badPoint := append([]byte(nil), pub...)
	// the last 97 bytes are the uncompressed P-384 point; 0x05 is not a valid SEC1 prefix
	badPoint[envelope.PublicKeySize-97] = 0x05

	v1, err := ecies.GenerateKey(elliptic.P521())
	require.NoError(t, err)

	tests := []struct {
		name string
		run  func() error
	}{
		{name: "private key too short", run: func() error { _, err := envelope.ParsePrivateKey(make([]byte, 31)); return err }},
		{name: "private key too long", run: func() error { _, err := envelope.ParsePrivateKey(make([]byte, 33)); return err }},
		{name: "public key too short", run: func() error { _, err := envelope.ParsePublicKey(pub[:len(pub)-1]); return err }},
		{name: "public key bad point", run: func() error { _, err := envelope.ParsePublicKey(badPoint); return err }},
		{name: "v1 public key", run: func() error { _, err := envelope.ParsePublicKey(v1.Pub.Bytes()); return err }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ErrorIs(t, tt.run(), envelope.ErrInvalidKey)
		})
	}

	_, err = envelope.PrivateKeyFromBase64("%%%")
	assert.ErrorIs(t, err, envelope.ErrInvalidEncoding)
	_, err = envelope.PublicKeyFromBase64("%%%")
	assert.ErrorIs(t, err, envelope.ErrInvalidEncoding)
}

func Test_Errors_AreDistinct(t *testing.T) {
	all := []error{
		envelope.ErrCiphertextTooShort,
		envelope.ErrUnsupportedVersion,
		envelope.ErrKeyIDMismatch,
		envelope.ErrDecryptionFailed,
		envelope.ErrInvalidKey,
		envelope.ErrInvalidEncoding,
	}
	for i, a := range all {
		for j, b := range all {
			if i != j {
				assert.False(t, errors.Is(a, b), "%v is %v", a, b)
			}
		}
	}
}

func Test_PrivateKey_DoesNotFormatSecret(t *testing.T) {
	priv := newKey(t)
	secretHex := hex.EncodeToString(priv.Bytes())
	secretB64 := priv.Base64()

	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(format, priv)
		assert.NotContains(t, out, secretHex, format)
		assert.NotContains(t, out, secretB64, format)
		assert.Contains(t, out, priv.KeyID().String(), format)
	}
}

func Test_ZeroValueKeys_AreRejected(t *testing.T) {
	ciphertext, err := envelope.Encrypt([]byte(testCardNumber), newKey(t).PublicKey())
	require.NoError(t, err)

	_, err = envelope.Encrypt([]byte(testCardNumber), &envelope.PublicKey{})
	assert.ErrorIs(t, err, envelope.ErrInvalidKey)

	_, err = envelope.Decrypt(ciphertext, &envelope.PrivateKey{})
	assert.ErrorIs(t, err, envelope.ErrInvalidKey)
}

func Test_PrivateKey_String_ZeroValue(t *testing.T) {
	var nilKey *envelope.PrivateKey
	assert.Equal(t, "envelope.PrivateKey(invalid)", nilKey.String())
	assert.Equal(t, "envelope.PrivateKey(invalid)", (&envelope.PrivateKey{}).String())
}

func Test_PrivateKey_ByValue_DoesNotFormatSecret(t *testing.T) {
	priv := newKey(t)
	seed := priv.Bytes()
	holder := struct{ K envelope.PrivateKey }{K: *priv}

	for _, format := range []string{"%v", "%+v", "%#v"} {
		for _, value := range []any{*priv, holder} {
			out := fmt.Sprintf(format, value)
			assert.NotContains(t, out, hex.EncodeToString(seed), format)
			assert.NotContains(t, out, fmt.Sprint(seed), format)
			assert.NotContains(t, out, fmt.Sprintf("%#v", seed), format)
		}
	}
}

func Test_Base64_IsStrict(t *testing.T) {
	priv := newKey(t)
	encoded, err := envelope.EncryptToBase64([]byte(testCardNumber), priv.PublicKey())
	require.NoError(t, err)

	tests := []struct {
		name  string
		input string
	}{
		{name: "line break", input: encoded[:40] + "\n" + encoded[40:]},
		{name: "carriage return", input: encoded[:40] + "\r\n" + encoded[40:]},
		{name: "url alphabet", input: "-_" + encoded[2:]},
		{name: "missing padding", input: "BA"},
		{name: "non-zero padding bits", input: "BB=="},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := envelope.DecryptBase64(tt.input, priv)
			assert.ErrorIs(t, err, envelope.ErrInvalidEncoding)
		})
	}

	_, err = envelope.PublicKeyFromBase64(priv.PublicKey().Base64() + "\n")
	assert.ErrorIs(t, err, envelope.ErrInvalidEncoding)
	_, err = envelope.PrivateKeyFromBase64("\n" + priv.Base64())
	assert.ErrorIs(t, err, envelope.ErrInvalidEncoding)
}

func Test_Concurrent_EncryptDecrypt(t *testing.T) {
	priv := newKey(t)
	pub := priv.PublicKey()

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ciphertext, err := envelope.Encrypt([]byte(testCardNumber), pub)
			if err != nil {
				errs <- err
				return
			}
			plaintext, err := envelope.Decrypt(ciphertext, priv)
			if err != nil {
				errs <- err
				return
			}
			if string(plaintext) != testCardNumber {
				errs <- errors.New("plaintext mismatch")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}
}
