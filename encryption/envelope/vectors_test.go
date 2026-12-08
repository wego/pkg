package envelope_test

import (
	"crypto/hpke"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wego/pkg/encryption/envelope"
)

// Regenerate with: go test ./envelope -run Test_GenerateVectors -update
var update = flag.Bool("update", false, "regenerate testdata/v2_test_vectors.json")

const (
	vectorsFile = "testdata/v2_test_vectors.json"

	// vectorKeySeed is a published test-only private key: the 32 ASCII bytes below.
	// Never use it outside tests.
	vectorKeySeed = "wego-card-envelope-v2-test-key-1"

	// vectorRandomLabel seeds the fixed encapsulation randomness of each vector.
	vectorRandomLabel = "wego-card-envelope-v2-test-vector-"
)

var vectorPlaintexts = []struct {
	name      string
	plaintext string
}{
	{name: "visa test card", plaintext: "4111111111111111"},
	{name: "mastercard test card", plaintext: "5555555555554444"},
	{name: "empty plaintext", plaintext: ""},
	{name: "structured test card data", plaintext: `{"number":"4111111111111111","cvv":"123","expiry":"12/30"}`},
}

type vectorFile struct {
	Description string          `json:"description"`
	Suite       vectorSuite     `json:"suite"`
	Key         vectorKey       `json:"key"`
	Valid       []validVector   `json:"valid"`
	Invalid     []invalidVector `json:"invalid"`
	Detect      []detectVector  `json:"detect"`
}

type vectorSuite struct {
	VersionTag string `json:"version_tag"`
	KEMID      uint16 `json:"kem_id"`
	KDFID      uint16 `json:"kdf_id"`
	AEADID     uint16 `json:"aead_id"`
	InfoLabel  string `json:"info_label"`
}

type vectorKey struct {
	PrivateKey string `json:"private_key"`
	PublicKey  string `json:"public_key"`
	KeyID      string `json:"key_id"`
}

type validVector struct {
	Name                  string `json:"name"`
	Plaintext             string `json:"plaintext"`
	MLKEMEncapsRandomness string `json:"mlkem_encaps_randomness"`
	P384EphemeralPrivate  string `json:"p384_ephemeral_private_key"`
	Info                  string `json:"info"`
	SharedSecret          string `json:"shared_secret"`
	Key                   string `json:"key"`
	BaseNonce             string `json:"base_nonce"`
	Enc                   string `json:"enc"`
	CT                    string `json:"ct"`
	Ciphertext            string `json:"ciphertext"`
	CiphertextBase64      string `json:"ciphertext_base64"`
}

type invalidVector struct {
	Name       string `json:"name"`
	Ciphertext string `json:"ciphertext"`
	Error      string `json:"error"`
}

type detectVector struct {
	FirstByte string `json:"first_byte"`
	Version   string `json:"version"`
}

var vectorErrors = map[string]error{
	"ciphertext_too_short": envelope.ErrCiphertextTooShort,
	"unsupported_version":  envelope.ErrUnsupportedVersion,
	"key_id_mismatch":      envelope.ErrKeyIDMismatch,
	"decryption_failed":    envelope.ErrDecryptionFailed,
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	raw, err := os.ReadFile(vectorsFile)
	require.NoError(t, err)

	var vf vectorFile
	require.NoError(t, json.Unmarshal(raw, &vf))
	require.NotEmpty(t, vf.Valid)
	require.NotEmpty(t, vf.Invalid)
	require.NotEmpty(t, vf.Detect)
	return vf
}

// vectorRandomness returns the fixed encapsulation randomness of vector i:
// SHAKE256(label || i) read as 32 bytes of ML-KEM randomness, then 48 bytes
// of P-384 ephemeral private key.
func vectorRandomness(i int) (mlkemRandom, p384Ephemeral []byte) {
	xof := sha3.NewSHAKE256()
	_, _ = xof.Write([]byte(vectorRandomLabel + strconv.Itoa(i)))
	mlkemRandom = make([]byte, 32)
	p384Ephemeral = make([]byte, 48)
	_, _ = xof.Read(mlkemRandom)
	_, _ = xof.Read(p384Ephemeral)
	return mlkemRandom, p384Ephemeral
}

// Test_Vectors checks the published vectors with three implementations: this
// package, crypto/hpke directly, and the reference in reference_test.go, which
// also rebuilds every valid envelope byte for byte from its fixed randomness.
func Test_Vectors(t *testing.T) {
	vf := loadVectors(t)

	assert.Equal(t, "20", vf.Suite.VersionTag)
	assert.Equal(t, uint16(0x0051), vf.Suite.KEMID)
	assert.Equal(t, uint16(0x0001), vf.Suite.KDFID)
	assert.Equal(t, uint16(0x0002), vf.Suite.AEADID)
	assert.Equal(t, refInfo, vf.Suite.InfoLabel)

	seed := mustHex(t, vf.Key.PrivateKey)
	assert.Equal(t, vectorKeySeed, string(seed))
	pubBytes := mustHex(t, vf.Key.PublicKey)
	keyID := mustHex(t, vf.Key.KeyID)

	// key encoding and key ID: package, reference, crypto/hpke
	priv, err := envelope.ParsePrivateKey(seed)
	require.NoError(t, err)
	assert.Equal(t, pubBytes, priv.PublicKey().Bytes())
	gotKeyID := priv.KeyID()
	assert.Equal(t, keyID, gotKeyID[:])

	ref, err := refExpandPrivateKey(seed)
	require.NoError(t, err)
	assert.Equal(t, pubBytes, ref.publicKey())
	sum := sha256.Sum256(pubBytes)
	assert.Equal(t, keyID, sum[:8])

	kem := hpke.MLKEM1024P384()
	require.Equal(t, vf.Suite.KEMID, kem.ID())
	sk, err := kem.NewPrivateKey(seed)
	require.NoError(t, err)
	assert.Equal(t, pubBytes, sk.PublicKey().Bytes())
	kdf, err := hpke.NewKDF(vf.Suite.KDFID)
	require.NoError(t, err)
	aead, err := hpke.NewAEAD(vf.Suite.AEADID)
	require.NoError(t, err)

	for _, v := range vf.Valid {
		t.Run("valid/"+v.Name, func(t *testing.T) {
			ciphertext := mustHex(t, v.Ciphertext)
			info := mustHex(t, v.Info)
			enc := mustHex(t, v.Enc)
			ct := mustHex(t, v.CT)

			// reference: rebuild the envelope from the fixed randomness
			assert.Equal(t, refBuildInfo(keyID), info)
			sealed, err := refSeal(pubBytes, info, mustHex(t, v.MLKEMEncapsRandomness), mustHex(t, v.P384EphemeralPrivate), []byte(v.Plaintext))
			require.NoError(t, err)
			assert.Equal(t, ciphertext, sealed.envelope)
			assert.Equal(t, enc, sealed.enc)
			assert.Equal(t, ct, sealed.ct)
			assert.Equal(t, mustHex(t, v.SharedSecret), sealed.sharedSecret)
			assert.Equal(t, mustHex(t, v.Key), sealed.key)
			assert.Equal(t, mustHex(t, v.BaseNonce), sealed.baseNonce)
			assert.Equal(t, base64.StdEncoding.EncodeToString(ciphertext), v.CiphertextBase64)

			opened, err := refOpen(ref, ciphertext)
			require.NoError(t, err)
			assert.Equal(t, v.Plaintext, string(opened))

			// this package
			assert.Equal(t, envelope.VersionV2, envelope.Detect(ciphertext))
			plaintext, err := envelope.Decrypt(ciphertext, priv)
			require.NoError(t, err)
			assert.Equal(t, v.Plaintext, string(plaintext))
			plaintext, err = envelope.DecryptBase64(v.CiphertextBase64, priv)
			require.NoError(t, err)
			assert.Equal(t, v.Plaintext, string(plaintext))

			// crypto/hpke directly
			plaintext, err = hpke.Open(sk, kdf, aead, info, append(append([]byte(nil), enc...), ct...))
			require.NoError(t, err)
			assert.Equal(t, v.Plaintext, string(plaintext))
		})
	}

	for _, v := range vf.Invalid {
		t.Run("invalid/"+v.Name, func(t *testing.T) {
			wantErr, ok := vectorErrors[v.Error]
			require.True(t, ok, "unknown error code %q", v.Error)

			ciphertext := mustHex(t, v.Ciphertext)
			plaintext, err := envelope.Decrypt(ciphertext, priv)
			assert.ErrorIs(t, err, wantErr)
			assert.Nil(t, plaintext)

			_, err = refOpen(ref, ciphertext)
			assert.Error(t, err)
		})
	}

	for _, v := range vf.Detect {
		t.Run("detect/"+v.FirstByte, func(t *testing.T) {
			assert.Equal(t, v.Version, envelope.Detect(mustHex(t, v.FirstByte)).String())
		})
	}
}

// Test_GenerateVectors rewrites testdata/v2_test_vectors.json when run with -update.
// The reference implementation builds every envelope from fixed randomness, so
// the output does not depend on the Go release.
func Test_GenerateVectors(t *testing.T) {
	if !*update {
		t.Skip("run with -update to regenerate the vectors")
	}

	ref, err := refExpandPrivateKey([]byte(vectorKeySeed))
	require.NoError(t, err)
	pub := ref.publicKey()
	keyID := refKeyID(pub)
	info := refBuildInfo(keyID)

	vf := vectorFile{
		Description: "Test vectors for the v2 card-encryption envelope (see envelope/SPEC.md). " +
			"Test-only key and test card numbers: never use this key outside tests. " +
			"Byte fields are lowercase hex unless the name ends in _base64. Plaintext is UTF-8. " +
			"ciphertext = 0x20 || key_id || enc || ct.",
		Suite: vectorSuite{
			VersionTag: "20",
			KEMID:      0x0051,
			KDFID:      0x0001,
			AEADID:     0x0002,
			InfoLabel:  refInfo,
		},
		Key: vectorKey{
			PrivateKey: hex.EncodeToString([]byte(vectorKeySeed)),
			PublicKey:  hex.EncodeToString(pub),
			KeyID:      hex.EncodeToString(keyID),
		},
	}

	seal := func(i int, sealInfo []byte, plaintext string) refSealed {
		mlkemRandom, p384Ephemeral := vectorRandomness(i)
		sealed, err := refSeal(pub, sealInfo, mlkemRandom, p384Ephemeral, []byte(plaintext))
		require.NoError(t, err)
		return sealed
	}

	for i, p := range vectorPlaintexts {
		mlkemRandom, p384Ephemeral := vectorRandomness(i)
		sealed := seal(i, info, p.plaintext)
		vf.Valid = append(vf.Valid, validVector{
			Name:                  p.name,
			Plaintext:             p.plaintext,
			MLKEMEncapsRandomness: hex.EncodeToString(mlkemRandom),
			P384EphemeralPrivate:  hex.EncodeToString(p384Ephemeral),
			Info:                  hex.EncodeToString(info),
			SharedSecret:          hex.EncodeToString(sealed.sharedSecret),
			Key:                   hex.EncodeToString(sealed.key),
			BaseNonce:             hex.EncodeToString(sealed.baseNonce),
			Enc:                   hex.EncodeToString(sealed.enc),
			CT:                    hex.EncodeToString(sealed.ct),
			Ciphertext:            hex.EncodeToString(sealed.envelope),
			CiphertextBase64:      base64.StdEncoding.EncodeToString(sealed.envelope),
		})
	}

	base := seal(0, info, vectorPlaintexts[0].plaintext).envelope
	mutated := func(f func(b []byte) []byte) string {
		return hex.EncodeToString(f(append([]byte(nil), base...)))
	}
	wrongInfo := func(i int, sealInfo []byte) string {
		return hex.EncodeToString(seal(i, sealInfo, vectorPlaintexts[0].plaintext).envelope)
	}
	n := len(vectorPlaintexts)
	vf.Invalid = []invalidVector{
		{Name: "empty input", Ciphertext: "", Error: "ciphertext_too_short"},
		{Name: "version byte only", Ciphertext: "20", Error: "ciphertext_too_short"},
		{Name: "v1 first byte only", Ciphertext: "04", Error: "unsupported_version"},
		{Name: "truncated below the minimum length", Ciphertext: mutated(func(b []byte) []byte { return b[:envelope.Overhead-1] }), Error: "ciphertext_too_short"},
		{Name: "v1 version byte", Ciphertext: mutated(func(b []byte) []byte { b[0] = 0x04; return b }), Error: "unsupported_version"},
		{Name: "unknown version byte", Ciphertext: mutated(func(b []byte) []byte { b[0] = 0x30; return b }), Error: "unsupported_version"},
		{Name: "key ID of another key", Ciphertext: mutated(func(b []byte) []byte { b[1] ^= 0x01; return b }), Error: "key_id_mismatch"},
		{Name: "flipped bit in the ML-KEM part of enc", Ciphertext: mutated(func(b []byte) []byte { b[9] ^= 0x01; return b }), Error: "decryption_failed"},
		{Name: "flipped bit in the P-384 part of enc", Ciphertext: mutated(func(b []byte) []byte { b[9+envelope.EncapsulatedKeySize-1] ^= 0x01; return b }), Error: "decryption_failed"},
		{Name: "flipped bit in the AEAD ciphertext", Ciphertext: mutated(func(b []byte) []byte { b[9+envelope.EncapsulatedKeySize] ^= 0x01; return b }), Error: "decryption_failed"},
		{Name: "flipped bit in the AEAD tag", Ciphertext: mutated(func(b []byte) []byte { b[len(b)-1] ^= 0x01; return b }), Error: "decryption_failed"},
		{Name: "trailing byte", Ciphertext: mutated(func(b []byte) []byte { return append(b, 0x00) }), Error: "decryption_failed"},
		{Name: "sealed with an empty info", Ciphertext: wrongInfo(n, nil), Error: "decryption_failed"},
		{Name: "sealed with the key ID as hex text in info", Ciphertext: wrongInfo(n+1, append(append([]byte(refInfo), 0x20), hex.EncodeToString(keyID)...)), Error: "decryption_failed"},
		{Name: "sealed without the version byte in info", Ciphertext: wrongInfo(n+2, append([]byte(refInfo), keyID...)), Error: "decryption_failed"},
	}

	vf.Detect = []detectVector{
		{FirstByte: "04", Version: "v1"},
		{FirstByte: "20", Version: "v2"},
		{FirstByte: "00", Version: "unknown"},
		{FirstByte: "02", Version: "unknown"},
		{FirstByte: "03", Version: "unknown"},
		{FirstByte: "30", Version: "unknown"},
	}

	out, err := json.MarshalIndent(vf, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll("testdata", 0o755))
	require.NoError(t, os.WriteFile(vectorsFile, append(out, '\n'), 0o644))
}
