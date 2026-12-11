# Card-encryption envelope, version 2

Status: draft. It needs PCI and InfoSec review before any client ships it.

This document specifies the v2 envelope that clients use to encrypt card data
for the Wego payments service. Package `envelope` is the Go reference
implementation. `testdata/v2_test_vectors.json` holds the shared test vectors.

## 1. Why v2

v1 (package `ecies`) is ECIES over P-521. Someone who records v1 ciphertext
today can decrypt it once a quantum computer breaks P-521 ("harvest now,
decrypt later"). v1 also has no version field and no key ID, so a recipient
cannot add a scheme beside it or rotate keys without guessing.

v2 uses a standard hybrid post-quantum HPKE suite. It stays secure while
either ML-KEM-1024 or P-384 holds. It adds a version byte and a key ID.

## 2. Algorithms

v2 is HPKE ([RFC 9180]) in base mode (`mode_base`, 0x00), with one fixed suite:

| Component | Algorithm | HPKE ID |
| --- | --- | --- |
| KEM | MLKEM1024-P384 ([draft-ietf-hpke-pq]) | `0x0051` |
| KDF | HKDF-SHA384 | `0x0002` |
| AEAD | AES-256-GCM | `0x0002` |

- The suite is fixed by the version byte. It is not negotiated, and the
  envelope does not carry the HPKE IDs.
- MLKEM1024-P384 is the hybrid KEM that [draft-ietf-hpke-pq] defines, with
  code point `0x0051`. The draft is not an RFC yet. The KEM combines the
  ML-KEM-1024 and P-384 shared secrets itself, so v2 adds no combiner.
  Appendix A writes out every KEM step, so a platform can check its library
  against this spec and not only against a draft revision.
- `psk`, `psk_id` and `aad` are empty. Each envelope uses one single-shot
  HPKE context and one AEAD operation (sequence number 0). The exporter is
  not used.

The Go reference uses `crypto/hpke` from the Go standard library (Go 1.26 or
later): `hpke.MLKEM1024P384()`, `hpke.HKDFSHA384()`, `hpke.AES256GCM()`.

## 3. Wire format

All lengths are in bytes. `||` is concatenation.

```
envelope = version || key_id || enc || ct
```

| Field | Length | Content |
| --- | --- | --- |
| `version` | 1 | `0x20` |
| `key_id` | 8 | key ID of the recipient public key (section 5) |
| `enc` | 1665 | HPKE encapsulated key: ML-KEM-1024 ciphertext (1568) `\|\|` uncompressed P-384 point (97) |
| `ct` | plaintext + 16 | HPKE ciphertext: AES-256-GCM output with its 16-byte tag at the end |

- Total length = plaintext length + 1690. The minimum valid length is 1690
  (empty plaintext).
- `enc || ct` is exactly what HPKE single-shot `Seal` returns, and what
  single-shot `Open` takes.
- Over a text transport, the envelope is encoded in standard base64 with
  padding ([RFC 4648] section 4), the same as v1. Decoders are strict: they
  reject line breaks, characters outside the alphabet, missing padding and
  non-zero padding bits. So each envelope has exactly one text form.
- This spec sets no maximum length. The API that carries the envelope sets
  one, and the recipient checks it before it decodes the text.

### HPKE info

```
info = "wego-card-envelope" || version || key_id
```

`"wego-card-envelope"` is 18 ASCII bytes, so `info` is 27 bytes. Because the
version and key ID feed the HPKE key schedule, a header rewritten to another
version or key ID makes decryption fail.

### Plaintext

The plaintext is the bytes the client wants to protect, for example the card
number as ASCII digits with no spaces. This spec does not define the plaintext
structure. The API that carries the envelope does.

## 4. Version detection

The first byte tells the formats apart:

| First byte | Format |
| --- | --- |
| `0x04` | v1: ECIES P-521. The ciphertext starts with an uncompressed EC point. |
| `0x20` | v2: this spec |
| anything else | unknown: reject |

Rules for future versions:

- A version byte is never `0x00` to `0x07`. Those are the SEC1 point
  prefixes (`0x00` infinity, `0x02`/`0x03` compressed, `0x04` uncompressed,
  `0x06`/`0x07` hybrid), so no version can be mistaken for an EC point.
- A new suite or layout takes a new version byte (for example `0x30`). A
  version byte never changes meaning.

In standard base64 text, a v1 envelope starts with `B` and a v2 envelope
starts with `I`. A recipient can count versions from the text, but it decodes
the text before it decrypts.

Go: `envelope.Detect(raw)` returns `VersionV1`, `VersionV2` or `VersionUnknown`.
It reads only the first byte. Decryption validates the rest.

## 5. Keys

### Private key

The serialized private key is the 32-byte seed that `SerializePrivateKey`
outputs for MLKEM1024-P384 ([draft-ietf-hpke-pq]). `DeserializePrivateKey`
expands the seed with SHAKE256 into the ML-KEM-1024 and P-384 keys.

- Text form: standard base64 with padding (44 characters).
- The seed is a secret. Only the decrypting service holds it.
- The test key in the vectors (section 8) is public. A recipient refuses to
  load it, or its key ID `cb6238b42d6fe330`, outside tests.

### Public key

The serialized public key is 1665 bytes: the ML-KEM-1024 encapsulation key
(1568) followed by the uncompressed P-384 point (97), as `SerializePublicKey`
outputs it.

- Text form: standard base64 with padding (2220 characters). This string is
  what the service publishes to clients.
- A client must reject a public key that is not exactly 1665 bytes, or whose
  parts do not parse.

### Key ID

```
key_id = SHA-256(serialized public key)[0:8]
```

- The key ID is a fingerprint, so the public key alone is enough for a client.
  There is no registry to keep in step, and a client cannot pair a key with the
  wrong ID.
- Text form (logs, configuration): 16 lowercase hex characters.
- Rotation: the service can hold several private keys and choose one by the
  key ID in the envelope (`envelope.ParseKeyID`). Moving a key into a KMS does
  not change its key ID.
- A key ID is not secret, and it is not an authenticator. 8 bytes make an
  accidental collision between a handful of live keys negligible. A deliberate
  collision gains nothing, because the HPKE decapsulation still needs the
  matching private key.

## 6. Encryption

Input: the recipient public key `pkR` (with its `key_id`) and the plaintext.

1. `info = "wego-card-envelope" || 0x20 || key_id`
2. `enc, ct = HPKE.SealBase(pkR, info, aad = "", plaintext)` with the suite in
   section 2. Use fresh randomness for every envelope.
3. Output `0x20 || key_id || enc || ct`.

Go: `envelope.Encrypt(plaintext, pub)` and `envelope.EncryptToBase64`.

## 7. Decryption and errors

Input: the envelope and a private key `skR`.

| Step | Check | Error (Go sentinel) |
| --- | --- | --- |
| 1 | length is at least 1 | `ErrCiphertextTooShort` |
| 2 | `version == 0x20` | `ErrUnsupportedVersion` |
| 3 | length is at least 1690 | `ErrCiphertextTooShort` |
| 4 | `key_id` matches the key ID of `skR` | `ErrKeyIDMismatch` |
| 5 | `HPKE.OpenBase(enc, skR, info, aad = "", ct)` succeeds | `ErrDecryptionFailed` |

Rules:

- Do not parse or decrypt past the first failed check.
- One error covers every HPKE failure in step 5: a malformed `enc`, a P-384
  point that is not on the curve, an ML-KEM implicit rejection, a wrong AEAD
  tag, extra or missing bytes. Do not tell callers which one happened.
- Error messages and logs never contain the plaintext, the private key, or
  ciphertext bytes. Logs can contain the key ID and the version.
- A recipient that still accepts v1 routes a `0x04` input to the v1 decryptor
  (section 4) before step 2.
- Base64 input that does not decode is `ErrInvalidEncoding`. A key that is nil,
  the wrong length or malformed is `ErrInvalidKey`.

## 8. Test vectors

`testdata/v2_test_vectors.json` has:

- `suite`: the version tag, the HPKE IDs and the info label.
- `key`: a test-only private key (the 32 ASCII bytes
  `wego-card-envelope-v2-test-key-1`), its public key and its key ID. Never use
  this key outside tests.
- `valid`: envelopes of test card data, including an empty plaintext. Each
  vector gives the fixed encapsulation randomness (`mlkem_encaps_randomness`,
  the 32-byte ML-KEM input `m`, and `p384_ephemeral_private_key`, 48 bytes),
  the intermediate values `shared_secret`, `key` and `base_nonce`, then
  `info`, `enc`, `ct`, the whole envelope in hex and in base64, and the
  expected plaintext.
- `invalid`: inputs that must fail, with the expected error code
  (`ciphertext_too_short`, `unsupported_version`, `key_id_mismatch`,
  `decryption_failed`). Three of them are sealed with a wrong `info`: empty,
  the key ID as hex text, and no version byte.
- `detect`: first bytes and the version they map to.

Byte fields are lowercase hex unless the name ends in `_base64`. The
plaintext is UTF-8.

Every platform, encrypt-only clients too, proves conformance with all of
these steps:

1. Key handling: derive the public key and the key ID from `key.private_key`,
   and match `key.public_key` and `key.key_id`.
2. Decryption: decrypt every `valid` vector to its plaintext, and reject every
   `invalid` vector. A recipient also matches the error code. A client that
   ships no decryptor runs this step in its test suite only.
3. Encryption, fixed randomness: where the library accepts fixed encapsulation
   randomness, build each `valid` envelope from its randomness and match it
   byte for byte. Match `shared_secret`, `key` and `base_nonce` to find the
   failing step.
4. Encryption, real randomness: encrypt a test card number to
   `key.public_key`, and have the Go reference decrypt the result, for
   example in a CI job that reads the envelope as a fixture. A client must not
   prove its encryptor only with its own decryptor, because the same `info`
   bug on both sides would pass.

The vectors do not depend on the Go release. The Go tests build them with a
second implementation of this spec (`reference_test.go`) that does not use
`crypto/hpke`, and check them against `crypto/hpke` and this package.
Regenerate them with `go test ./envelope -run Test_GenerateVectors -update`.

## 9. Platform notes

- Go: `crypto/hpke` (Go 1.26 or later).
- Other platforms need an HPKE library that supports MLKEM1024-P384 as
  Appendix A describes it. The vectors are the conformance check. Do not ship
  a client that has not passed them.
- Web: WebCrypto has no ML-KEM, so a vetted library is needed.

## Appendix A. MLKEM1024-P384 in full

This appendix restates the KEM as Go's `crypto/hpke` (Go 1.26) implements it.
If it disagrees with [draft-ietf-hpke-pq], the vectors decide, and the
disagreement goes back to review.

Notation: `SHAKE256(x)` is an extendable output, read in order.
ML-KEM-1024 is [FIPS 203]. P-384 points are uncompressed SEC1 (97 bytes).

Private key expansion (`DeserializePrivateKey`), from the 32-byte `seed`:

1. Start `SHAKE256(seed)`.
2. Read 64 bytes. They are the ML-KEM-1024 seed `d || z`. Derive the
   decapsulation key `dk_PQ` and the encapsulation key `ek_PQ` (1568 bytes).
3. Read 48 bytes as a big-endian P-384 scalar. If it is 0 or not below the
   group order, read the next 48 bytes and try again. The result is `sk_T`,
   and `ek_T` (97 bytes) is its public point.
4. The public key is `ek_PQ || ek_T`.

Encapsulation, to public key `ek_PQ || ek_T`:

1. `(ss_PQ, ct_PQ) = ML-KEM-1024.Encaps(ek_PQ)`, with 32 bytes of randomness `m`.
2. Make an ephemeral P-384 key `sk_E`. `ct_T` is its public point (97 bytes).
3. `ss_T` is the x-coordinate of `sk_E * ek_T` (48 bytes).
4. `shared_secret = SHA3-256(ss_PQ || ss_T || ct_T || ek_T || "MLKEM1024-P384")`
5. `enc = ct_PQ || ct_T` (1665 bytes).

Decapsulation reverses it: `ss_PQ = ML-KEM-1024.Decaps(dk_PQ, ct_PQ)`, `ss_T`
is the x-coordinate of `sk_T * ct_T`, and the same SHA3-256 gives
`shared_secret`. A `ct_T` that is not a valid P-384 point fails.

Key schedule (RFC 9180 base mode, HKDF-SHA384, `Nk = 32`, `Nn = 12`):

```
suite_id  = "HPKE" || 0x0051 || 0x0002 || 0x0002
context   = 0x00 || LabeledExtract("", "psk_id_hash", "")
                 || LabeledExtract("", "info_hash", info)
secret    = LabeledExtract(shared_secret, "secret", "")
key       = LabeledExpand(secret, "key", context, 32)
base_nonce = LabeledExpand(secret, "base_nonce", context, 12)
ct        = AES-256-GCM.Seal(key, base_nonce, aad = "", plaintext)
```

`LabeledExtract` and `LabeledExpand` are as in RFC 9180 section 4, with the
`suite_id` above. The two-byte IDs are big-endian.

[FIPS 203]: https://csrc.nist.gov/pubs/fips/203/final
[RFC 9180]: https://www.rfc-editor.org/rfc/rfc9180.html
[RFC 4648]: https://www.rfc-editor.org/rfc/rfc4648.html
[draft-ietf-hpke-pq]: https://datatracker.ietf.org/doc/draft-ietf-hpke-pq/
