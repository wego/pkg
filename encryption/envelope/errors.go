package envelope

import "errors"

// Errors returned by this package. Match them with errors.Is. None of them
// carries plaintext, key material or ciphertext bytes.
var (
	// ErrCiphertextTooShort means the input is shorter than a v2 envelope can be.
	ErrCiphertextTooShort = errors.New("envelope: ciphertext is too short")
	// ErrUnsupportedVersion means the first byte is not the v2 tag. A v1
	// ciphertext (first byte 0x04) gets this error too; route it with Detect.
	ErrUnsupportedVersion = errors.New("envelope: unsupported envelope version")
	// ErrKeyIDMismatch means the envelope names a key other than the private key given.
	ErrKeyIDMismatch = errors.New("envelope: key ID does not match the private key")
	// ErrDecryptionFailed means HPKE decapsulation or AEAD authentication failed.
	ErrDecryptionFailed = errors.New("envelope: decryption failed")
	// ErrInvalidKey means a key is nil, has the wrong length or is malformed.
	ErrInvalidKey = errors.New("envelope: invalid key")
	// ErrInvalidEncoding means a base64 input could not be decoded.
	ErrInvalidEncoding = errors.New("envelope: invalid base64 encoding")
)
