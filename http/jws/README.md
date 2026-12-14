# http/jws

ML-DSA (FIPS 204) JWS signing and verification for
[lestrrat-go/jwx v2](https://github.com/lestrrat-go/jwx), and a key set that
picks the verification key by the `kid` header.

Needs Go 1.27 or later, for `crypto/mldsa`.

## Algorithms

| `alg` | NIST category | Public key | Signature | Signature, base64url |
| --- | --- | --- | --- | --- |
| `ML-DSA-44` | 2 | 1312 B | 2420 B | 3227 chars |
| `ML-DSA-65` (default) | 3 | 1952 B | 3309 B | 4412 chars |
| `ML-DSA-87` | 5 | 2592 B | 4627 B | 6170 chars |

The names, the `AKP` JWK key type and the empty ML-DSA context string come from
[RFC 9964](https://www.rfc-editor.org/rfc/rfc9964.html), which registers them
with IANA. The tests verify the RFC 9964 Appendix A.1 example JWKs and tokens.
Signing is hedged (randomized), as FIPS 204 recommends. Pre-hash
ML-DSA (HashML-DSA) is not supported, because RFC 9964 does not define it.

`DefaultAlgorithm` is `ML-DSA-65`. A forged JWT is only useful while the token
is valid, so there is no harvest-now-forge-later risk, and category 3 leaves a
wide margin. A `ML-DSA-65` JWT also fits in one 8 KB HTTP header line with room
for claims. A `ML-DSA-87` JWT comes close to that limit. If a policy asks for
category 5 (for example CNSA 2.0), use `ML-DSA-87`.

Importing the package registers all three algorithms with jwx, process-wide.
After that, plain `jws.Sign`, `jws.Verify`, `jwt.Sign` and `jwt.Parse` accept
them with raw `*mldsa.PrivateKey` and `*mldsa.PublicKey` keys.

## Keys

```go
sk, err := jws.GenerateKey(jws.DefaultAlgorithm)

seed := sk.Bytes()                // 32-byte private seed
raw := sk.PublicKey().Bytes()     // raw public key
sk, err = jws.NewPrivateKey(jws.MLDSA65, seed)
pk, err := jws.NewPublicKey(jws.MLDSA65, raw)

// RFC 9964 AKP JWK: {"kty":"AKP","alg":"ML-DSA-65","kid":"...","pub":"..."}
pubJWK, err := jws.NewPublicJWK("issuer-2027-01", pk)
privJWK, err := jws.NewPrivateJWK("issuer-2027-01", sk) // adds "priv": the seed
parsed, err := jws.ParseJWK(data)
```

jwx v2 has no `AKP` key type, so `JWK` is a plain struct. The seed sits in an
unexported field: `PrivateKey` decodes it and `HasPrivateKey` reports whether
it is there. `fmt` with any verb (also for a `JWK` inside another struct) leaves
it out, and so does `slog` when the attribute value is the `JWK` itself.
`json.Marshal` writes it, so any JSON encoder, including slog's JSON handler for
a slice or struct that holds a private `JWK`, writes it too. Log the `JWK`
itself or `Public()`.

Do not add an `AKP` key to a JWKS that a jwx v2 consumer reads, such as the
one `http/jwt` caches. jwx v2 fails the whole set on an `AKP` key
(`invalid key type from JSON (AKP)`), so its ES512 keys stop verifying too.
Publish ML-DSA public keys apart from that JWKS, and parse each with `ParseJWK`.

## Signing

```go
key := jws.Key{ID: "issuer-2027-01", Algorithm: jws.MLDSA65, Key: sk}
token, err := jws.SignJWT(tok, key)       // compact JWT, protected kid and typ "JWT"
compact, err := jws.Sign(payload, key)    // compact JWS, protected kid
```

Both refuse a key with no ID. `Key` also takes an `*ecdsa.PrivateKey` for
`ES256`, `ES384` or `ES512`, raw or as a `jwk.Key`. A `jwk.Key` with its own
`kid` must use `Key.ID` as that kid, or signing fails with `ErrKeyMismatch`:
jwx would put the `jwk.Key`'s kid in the header instead. `NewKeySet` applies
the same rule, so a rotation typo cannot register a key under another kid.
Signing also makes the key check that `NewKeySet` makes, so a key on the
wrong curve for its algorithm, or a symmetric algorithm such as `HS256`, fails
instead of signing a token that every key set refuses. A public key, raw or in
a `jwk.Key`, fails with `ErrUnsupportedKey`.

`fmt` with any verb, `slog` and `json.Marshal` show a `Key` as its ID,
algorithm and whether it is private, never the key material. That holds for
the `Key` value itself; a struct of your own that holds the raw private key
can still print it.

## Verifying with a key set

```go
set, err := jws.NewKeySet([]jws.Key{
	{ID: "issuer-es512", Algorithm: jwa.ES512, Key: ecPublicKey}, // raw or jwk.Key
	{ID: "issuer-2027-01", Algorithm: jws.MLDSA65, Key: pk},
}, jws.WithDefaultKeyID("issuer-es512"))

tok, err := set.ParseJWT(token, jwt.WithIssuer("issuer"), jwt.WithAudience("audience"))
```

`ParseJWT` takes claim checks only (`jwt.ValidateOption`), and a caller cannot
loosen it: signature verification cannot be turned off, no other key can be
added, the default `exp`, `nbf` and `iat` checks cannot be reset, the clock
cannot be replaced (`jwt.WithClock` fails with `ErrInvalidOption`), and
`jwt.WithAcceptableSkew` must be 0 to `MaxAcceptableSkew`, 5 minutes, for clock
drift, and `jwt.WithTruncation` at most `MaxTruncation`, 1 second (else it
fails with `ErrInvalidOption`). `KeySet` is also a
`jws.KeyProvider`, so `jwt.Parse(token, jwt.WithKeyProvider(set))` works, but
it skips the checks that only `ParseJWT` makes: the option limits above, and
the canonical form, JSON-object payload, `typ` and `exp` checks below. It
still runs the key selection, so it also verifies a token with no kid with
the `WithDefaultKeyID` key, and so does `jws.Verify` with the set as key
provider. `KeySet.Verify` refuses a token with no kid.

- The key is chosen by the protected `kid` header. An unknown kid fails with
  `ErrUnknownKeyID`. It never falls back to another key.
- The token's `alg` must equal the algorithm registered for its kid, or it
  fails with `ErrAlgorithmMismatch`. This blocks algorithm confusion, such as
  an `HS512` token keyed with a public key.
- A token with no kid is verified only with the `WithDefaultKeyID` key, and
  only by `ParseJWT`. Without a default, it fails with `ErrMissingKeyID`. This
  keeps JWTs from issuers that do not send a kid yet working during a
  migration. `Verify` always fails a token with no kid with `ErrMissingKeyID`,
  because `Sign` always sets one, so a legacy JWT with no `typ` cannot pass as
  a signed body.
- Only `ES256`, `ES384`, `ES512` and the three ML-DSA algorithms are allowed,
  with a matching curve or parameter set. If you give the set a private key,
  it keeps only the public key. The set keeps its own copy of each key, and
  `Key` and `FetchKeys` hand out other copies, so changing any of them never
  changes the set.
- A token with a `crit` header fails with `ErrInvalidToken`. No header
  extension is understood, and RFC 7515, section 4.1.11 says to reject one
  marked critical. jwx does not check `crit` itself. A `b64` header (RFC 7797
  unencoded payload) fails too, because jwx honors it even without `crit`.
- `Verify` and `ParseJWT` accept the canonical compact form only: each of the
  three segments must be the unpadded base64url encoding of its bytes. A
  newline, `=` padding or non-zero padding bits fail with `ErrInvalidToken`,
  and so do the JWS JSON forms. jwx alone would accept those spellings.
  This gives an ML-DSA token one encoding. An ECDSA token (`ES256`, `ES384`,
  `ES512`) still has two: replacing the signature's `s` with `N - s` gives
  another valid token. Refusing high-S is not an option, because Go's
  `ecdsa.Sign` does not normalize `s`. So key a replay or revocation store on
  the `jti` claim (or other decoded claims), never on the token string.
- `ParseJWT` needs `typ` to be `JWT` (any case, or `application/jwt`) on a
  token with a kid. Else it fails with `ErrInvalidToken`. Thus a JWS made with
  `Sign` for another purpose cannot pass as a JWT (RFC 8725, section 3.11). A
  token with no kid can leave out `typ`, as tokens from older issuers do.
- `Verify` refuses a token whose `typ` names a JWT, with `ErrInvalidToken`,
  also an explicitly typed one ending in `+jwt`, such as `at+jwt`.
  Thus an access token made with `SignJWT` cannot pass as a signed body when
  one key set serves both. Verify JWTs with `ParseJWT`.
- Explicitly typed JWTs (`typ` ending in `+jwt`, such as RFC 9068 `at+jwt`)
  are not supported: `ParseJWT` accepts only `JWT` and `application/jwt`, so
  both methods refuse them with `ErrInvalidToken`.
- `ParseJWT` needs the payload to be a JSON object that is not itself a JWS
  or JWE in JSON form. Else it fails with `ErrInvalidToken`. Without this,
  `jwt.Parse` would verify a JWS nested in the payload and return the inner
  token's claims, and that inner token would skip the canonical-form check.
  A payload that jwx reads as a JWK or JWK set (a top-level `kty` or `keys`
  member and no `aud`) fails with `ErrInvalidToken` too.
- If the token has `exp`, `nbf` or `iat`, `ParseJWT` checks them. To require
  `exp`, pass `jwt.WithRequiredClaim("exp")`. jwx reads an `exp` whose Unix
  time is 0 (such as `"exp": 0`), or the zero time (`"0001-01-01T00:00:00Z"`),
  as no expiry, so `ParseJWT` fails it with `ErrInvalidToken`.
- Give each key in a set one purpose: signing through `Sign` and `SignJWT`.
  `Verify` tells a signed body from a JWT by `typ` and kid, so an untyped JWT
  with a kid, signed by the same key elsewhere, would pass `Verify`.

You can match the errors of `NewKeySet`, `ParseJWK`, the signing helpers and
the key selection with `errors.Is`, also after `jwt.Parse` wraps them. Errors
from inside the ML-DSA verifier become a jwx verification error
(`jws.IsVerificationError`).

## No composite ES512 + ML-DSA mode

A key set lets an issuer send ES512 and ML-DSA tokens side by side, one at a
time, which is what a migration needs. A composite signature, where both
signatures must be valid, is left out because:

- The JOSE composite draft (`draft-ietf-jose-pq-composite-sigs`) is still a
  working-group draft and pairs ML-DSA with ES256 or ES384, not ES512.
- jwx accepts a multi-signature JWS if one of its signatures is valid. So two
  plain signatures in JWS JSON form do not require both. A composite needs its
  own algorithm and key format.
- It adds about 130 bytes of ECDSA signature to a token that is already large.
  The gain is protection against a flaw in ML-DSA itself.
