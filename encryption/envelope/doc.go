// Package envelope implements the v2 card-encryption envelope: HPKE (RFC 9180)
// base mode with the hybrid KEM MLKEM1024-P384, HKDF-SHA384 and AES-256-GCM,
// prefixed by a version byte and a key ID.
//
// The v1 format is the ECIES scheme in package ecies. A v1 ciphertext always
// starts with 0x04 (an uncompressed EC point); a v2 ciphertext starts with 0x20.
// Use Detect to route a ciphertext to the right decryptor during the migration.
//
// The wire format, key formats and test vectors are specified in SPEC.md and
// testdata/v2_test_vectors.json next to this file.
package envelope
