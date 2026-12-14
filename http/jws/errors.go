package jws

import "errors"

// Errors returned by this package. Match them with errors.Is. Errors from
// NewKeySet, ParseJWK, the signing helpers and KeySet key selection keep
// their identity through jws.Verify and jwt.Parse. Errors raised inside the
// ML-DSA verifier do not: jwx folds them into its own verification error
// (see jws.IsVerificationError).
var (
	// ErrUnsupportedAlgorithm means the algorithm is not one this package handles.
	ErrUnsupportedAlgorithm = errors.New("jws: unsupported algorithm")
	// ErrUnsupportedKey means the key's type does not fit the algorithm, or
	// Sign or SignJWT got a public key.
	ErrUnsupportedKey = errors.New("jws: unsupported key type")
	// ErrKeyMismatch means the key's type fits the algorithm but its parameter
	// set or curve does not, for example an ML-DSA-44 key for ML-DSA-65, or a
	// jwk.Key's own kid or alg differs from the ID or algorithm it is given.
	ErrKeyMismatch = errors.New("jws: key does not match algorithm")
	// ErrNoPrivateKey means a JWK has no "priv" member.
	ErrNoPrivateKey = errors.New("jws: JWK has no private key")
	// ErrInvalidJWK means a JWK is malformed or not an ML-DSA AKP key.
	ErrInvalidJWK = errors.New("jws: invalid JWK")
	// ErrInvalidKeySet means NewKeySet got an empty, duplicate or unknown kid.
	ErrInvalidKeySet = errors.New("jws: invalid key set")
	// ErrMissingKeyID means a token has no kid and the key set has no default
	// key, a token given to KeySet.Verify has no kid (the default key is for
	// ParseJWT only), or a signing key has no ID.
	ErrMissingKeyID = errors.New("jws: missing key ID")
	// ErrUnknownKeyID means a token's kid is not in the key set.
	ErrUnknownKeyID = errors.New("jws: unknown key ID")
	// ErrInvalidToken means a token given to KeySet.Verify or KeySet.ParseJWT
	// is not a canonical compact JWS, or its "typ" header is wrong for that
	// method (Verify refuses a JWT, ParseJWT needs one), or a token checked
	// against a KeySet has a "crit" or "b64" header. From ParseJWT it also
	// means the payload is not a claims object, or "exp" is a value that jwx
	// reads as no expiry.
	ErrInvalidToken = errors.New("jws: invalid token")
	// ErrAlgorithmMismatch means a token's alg header differs from the
	// algorithm registered for its kid.
	ErrAlgorithmMismatch = errors.New("jws: algorithm does not match key")
	// ErrInvalidOption means KeySet.ParseJWT got a claim option that would
	// widen its time checks: jwt.WithClock, jwt.WithAcceptableSkew outside 0
	// to MaxAcceptableSkew, or jwt.WithTruncation above MaxTruncation.
	ErrInvalidOption = errors.New("jws: option not allowed")
)
