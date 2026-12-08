package envelope_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wego/pkg/encryption/envelope"
)

// This file is a second implementation of SPEC.md, written from the spec with
// crypto/mlkem, crypto/ecdh, crypto/sha3, crypto/hkdf and crypto/cipher, and
// without crypto/hpke. It generates the test vectors with fixed randomness and
// cross-checks the package, so a bug in the package or in crypto/hpke cannot
// pass by agreeing with itself.

const (
	refKEMLabel = "MLKEM1024-P384"
	refInfo     = "wego-card-envelope"
	refMLKEMCT  = mlkem.CiphertextSize1024
	refEncSize  = mlkem.CiphertextSize1024 + 97
	refHeader   = 1 + 8
)

// suite_id = "HPKE" || I2OSP(kem_id, 2) || I2OSP(kdf_id, 2) || I2OSP(aead_id, 2)
var refSuiteID = []byte("HPKE\x00\x51\x00\x02\x00\x02")

type refKey struct {
	dk  *mlkem.DecapsulationKey1024
	skT *ecdh.PrivateKey
}

// refExpandPrivateKey expands the 32-byte seed: SHAKE256(seed) gives the
// 64-byte ML-KEM-1024 seed (d || z), then 48-byte P-384 scalar candidates
// until one is in [1, n-1].
func refExpandPrivateKey(seed []byte) (refKey, error) {
	if len(seed) != 32 {
		return refKey{}, errors.New("seed must be 32 bytes")
	}
	xof := sha3.NewSHAKE256()
	_, _ = xof.Write(seed)

	d := make([]byte, mlkem.SeedSize)
	_, _ = xof.Read(d)
	dk, err := mlkem.NewDecapsulationKey1024(d)
	if err != nil {
		return refKey{}, err
	}
	for {
		scalar := make([]byte, 48)
		_, _ = xof.Read(scalar)
		if skT, err := ecdh.P384().NewPrivateKey(scalar); err == nil {
			return refKey{dk: dk, skT: skT}, nil
		}
	}
}

func (k refKey) publicKey() []byte {
	return append(k.dk.EncapsulationKey().Bytes(), k.skT.PublicKey().Bytes()...)
}

func refKeyID(publicKey []byte) []byte {
	sum := sha256.Sum256(publicKey)
	return sum[:8]
}

func refBuildInfo(keyID []byte) []byte {
	return append(append([]byte(refInfo), 0x20), keyID...)
}

// refCombine is the MLKEM1024-P384 shared secret:
// SHA3-256(ss_PQ || ss_T || ct_T || ek_T || "MLKEM1024-P384").
func refCombine(ssPQ, ssT, ctT, ekT []byte) []byte {
	h := sha3.New256()
	for _, b := range [][]byte{ssPQ, ssT, ctT, ekT, []byte(refKEMLabel)} {
		_, _ = h.Write(b)
	}
	return h.Sum(nil)
}

func refLabeledExtract(salt []byte, label string, ikm []byte) []byte {
	in := bytes.Join([][]byte{[]byte("HPKE-v1"), refSuiteID, []byte(label), ikm}, nil)
	prk, err := hkdf.Extract(sha512.New384, in, salt)
	if err != nil {
		panic(err)
	}
	return prk
}

func refLabeledExpand(prk []byte, label string, info []byte, length int) []byte {
	in := binary.BigEndian.AppendUint16(nil, uint16(length))
	in = append(in, bytes.Join([][]byte{[]byte("HPKE-v1"), refSuiteID, []byte(label), info}, nil)...)
	out, err := hkdf.Expand(sha512.New384, prk, string(in), length)
	if err != nil {
		panic(err)
	}
	return out
}

// refKeySchedule is the RFC 9180 base-mode key schedule with empty psk and psk_id.
func refKeySchedule(sharedSecret, info []byte) (key, baseNonce []byte) {
	context := append([]byte{0x00}, refLabeledExtract(nil, "psk_id_hash", nil)...)
	context = append(context, refLabeledExtract(nil, "info_hash", info)...)
	secret := refLabeledExtract(sharedSecret, "secret", nil)
	return refLabeledExpand(secret, "key", context, 32), refLabeledExpand(secret, "base_nonce", context, 12)
}

type refSealed struct {
	envelope, enc, ct, sharedSecret, key, baseNonce []byte
}

// refSeal builds an envelope with fixed encapsulation randomness: the 32-byte
// ML-KEM randomness m and the 48-byte ephemeral P-384 private key. The info
// is a parameter so tests can build envelopes sealed with a wrong info.
func refSeal(publicKey, info, mlkemRandom, p384Ephemeral, plaintext []byte) (refSealed, error) {
	if len(publicKey) != mlkem.EncapsulationKeySize1024+97 {
		return refSealed{}, errors.New("public key must be 1665 bytes")
	}
	ekPQ, err := mlkem.NewEncapsulationKey1024(publicKey[:mlkem.EncapsulationKeySize1024])
	if err != nil {
		return refSealed{}, err
	}
	ekT := publicKey[mlkem.EncapsulationKeySize1024:]
	pkT, err := ecdh.P384().NewPublicKey(ekT)
	if err != nil {
		return refSealed{}, err
	}

	ssPQ, ctPQ, err := mlkemtest.Encapsulate1024(ekPQ, mlkemRandom)
	if err != nil {
		return refSealed{}, err
	}
	skE, err := ecdh.P384().NewPrivateKey(p384Ephemeral)
	if err != nil {
		return refSealed{}, err
	}
	ssT, err := skE.ECDH(pkT)
	if err != nil {
		return refSealed{}, err
	}
	ctT := skE.PublicKey().Bytes()

	sharedSecret := refCombine(ssPQ, ssT, ctT, ekT)
	key, baseNonce := refKeySchedule(sharedSecret, info)
	ct := refGCM(key).Seal(nil, baseNonce, plaintext, nil)
	enc := append(append([]byte(nil), ctPQ...), ctT...)

	return refSealed{
		envelope:     bytes.Join([][]byte{{0x20}, refKeyID(publicKey), enc, ct}, nil),
		enc:          enc,
		ct:           ct,
		sharedSecret: sharedSecret,
		key:          key,
		baseNonce:    baseNonce,
	}, nil
}

// refOpen decrypts an envelope following SPEC.md section 7.
func refOpen(k refKey, env []byte) ([]byte, error) {
	if len(env) < refHeader+refEncSize+16 || env[0] != 0x20 {
		return nil, errors.New("malformed envelope")
	}
	keyID := env[1:refHeader]
	if !bytes.Equal(keyID, refKeyID(k.publicKey())) {
		return nil, errors.New("key ID mismatch")
	}
	enc := env[refHeader : refHeader+refEncSize]
	ctPQ, ctT := enc[:refMLKEMCT], enc[refMLKEMCT:]

	ssPQ, err := k.dk.Decapsulate(ctPQ)
	if err != nil {
		return nil, err
	}
	pkE, err := ecdh.P384().NewPublicKey(ctT)
	if err != nil {
		return nil, err
	}
	ssT, err := k.skT.ECDH(pkE)
	if err != nil {
		return nil, err
	}

	sharedSecret := refCombine(ssPQ, ssT, ctT, k.skT.PublicKey().Bytes())
	key, baseNonce := refKeySchedule(sharedSecret, refBuildInfo(keyID))
	return refGCM(key).Open(nil, baseNonce, env[refHeader+refEncSize:], nil)
}

func refGCM(key []byte) cipher.AEAD {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return gcm
}

// Test_Reference_OpensPackageEnvelopes proves the package encrypts to the spec:
// the reference implementation opens what envelope.Encrypt produces.
func Test_Reference_OpensPackageEnvelopes(t *testing.T) {
	priv := newKey(t)
	ref, err := refExpandPrivateKey(priv.Bytes())
	require.NoError(t, err)
	require.Equal(t, priv.PublicKey().Bytes(), ref.publicKey())

	for _, plaintext := range []string{"", testCardNumber, "5555555555554444"} {
		ciphertext, err := envelope.Encrypt([]byte(plaintext), priv.PublicKey())
		require.NoError(t, err)

		opened, err := refOpen(ref, ciphertext)
		require.NoError(t, err)
		assert.Equal(t, plaintext, string(opened))
	}
}

// Test_Package_OpensReferenceEnvelopes proves the package decrypts to the spec.
func Test_Package_OpensReferenceEnvelopes(t *testing.T) {
	priv := newKey(t)
	pub := priv.PublicKey().Bytes()

	sealed, err := refSeal(pub, refBuildInfo(refKeyID(pub)), bytes.Repeat([]byte{0x11}, 32), bytes.Repeat([]byte{0x22}, 48), []byte(testCardNumber))
	require.NoError(t, err)

	plaintext, err := envelope.Decrypt(sealed.envelope, priv)
	require.NoError(t, err)
	assert.Equal(t, testCardNumber, string(plaintext))
}
