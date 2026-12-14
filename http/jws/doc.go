// Package jws adds ML-DSA (FIPS 204) signatures to lestrrat-go/jwx v2 and a
// key set that picks the verification key by the JWS "kid" header.
//
// Algorithm names, the "AKP" JWK key type and the empty ML-DSA context
// string follow RFC 9964, "ML-DSA for JOSE and COSE". Importing this package
// registers ML-DSA-44, ML-DSA-65 and ML-DSA-87 with jwx, so jws.Sign,
// jws.Verify, jwt.Sign and jwt.Parse accept them with raw crypto/mldsa keys.
// The registration is process-wide, like every jwx algorithm registration.
//
// A KeySet maps each kid to one algorithm and one public key. It can hold
// ES256, ES384 and ES512 keys next to ML-DSA keys, so a token issuer can run
// an old and a new key side by side during a rotation. Verification fails
// when the kid is unknown, or when the token's "alg" header differs from the
// algorithm registered for that kid. A token without a kid is verified only
// with the default key, and only when the set names one.
package jws
