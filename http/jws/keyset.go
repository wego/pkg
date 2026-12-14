package jws

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/lestrrat-go/jwx/v2"
	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"
	jwxjws "github.com/lestrrat-go/jwx/v2/jws"
	"github.com/lestrrat-go/jwx/v2/jwt"
)

// maxQuotedKeyID caps how much of an untrusted kid goes into an error message.
const maxQuotedKeyID = 64

// Key is a key with its ID and algorithm.
//
// To sign, Key holds an *mldsa.PrivateKey for ML-DSA or an *ecdsa.PrivateKey
// (or a jwk.Key holding one) for ES256, ES384 or ES512. In a KeySet it can
// hold the private or the public key; the set keeps only the public key.
//
// fmt (with any verb), slog and json.Marshal show only the ID, the algorithm
// and whether Key is private, never the key material.
type Key struct {
	ID        string
	Algorithm jwa.SignatureAlgorithm
	Key       any
}

// String describes the key without its key material.
func (k Key) String() string {
	return fmt.Sprintf("Key{kid:%q alg:%s private:%t}", k.ID, k.Algorithm, isPrivateKey(k.Key))
}

// Format prints String for every fmt verb, so no verb reaches the key.
func (k Key) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, k.String())
}

// LogValue describes the key to slog without its key material.
func (k Key) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("kid", k.ID),
		slog.String("alg", k.Algorithm.String()),
		slog.Bool("private", isPrivateKey(k.Key)),
	)
}

// MarshalJSON writes the ID, the algorithm and whether the key is private,
// never the key material. A Key is not a key format: publish a public key
// with NewPublicJWK or jwk.FromRaw.
func (k Key) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		KeyID     string `json:"kid"`
		Algorithm string `json:"alg"`
		Private   bool   `json:"private"`
	}{k.ID, k.Algorithm.String(), isPrivateKey(k.Key)})
}

// isPrivateKey reports whether key is a non-nil ECDSA or ML-DSA private key,
// raw or held in a jwk.Key.
func isPrivateKey(key any) bool {
	switch k := key.(type) {
	case *ecdsa.PrivateKey:
		return k != nil
	case *mldsa.PrivateKey:
		return k != nil
	case jwk.Key:
		var raw any
		if k.Raw(&raw) != nil {
			return false
		}
		return isPrivateKey(raw)
	}
	return false
}

// Sign signs payload as a compact JWS and puts key.ID in the protected "kid"
// header. A jwk.Key with its own kid must use key.ID as that kid: jwx would
// put the jwk.Key's kid in the header instead. The key must be private, else
// Sign fails with ErrUnsupportedKey, and must pass the check NewKeySet makes,
// else Sign fails with that error.
func Sign(payload []byte, key Key) ([]byte, error) {
	hdrs, err := protectedHeaders(key)
	if err != nil {
		return nil, err
	}
	return jwxjws.Sign(payload, jwxjws.WithKey(key.Algorithm, key.Key, jwxjws.WithProtectedHeaders(hdrs)))
}

// SignJWT signs tok as a compact JWT and puts key.ID in the protected "kid"
// header. The "typ" header is "JWT". A jwk.Key with its own kid must use
// key.ID as that kid, as for Sign.
func SignJWT(tok jwt.Token, key Key) ([]byte, error) {
	hdrs, err := protectedHeaders(key)
	if err != nil {
		return nil, err
	}
	if err := hdrs.Set(jwxjws.TypeKey, "JWT"); err != nil {
		return nil, err
	}
	return jwt.Sign(tok, jwt.WithKey(key.Algorithm, key.Key, jwxjws.WithProtectedHeaders(hdrs)))
}

func protectedHeaders(key Key) (jwxjws.Headers, error) {
	if key.ID == "" {
		return nil, fmt.Errorf("%w: signing key has no ID", ErrMissingKeyID)
	}
	if err := checkJWKKeyID(key); err != nil {
		return nil, err
	}
	// The same check NewKeySet makes, so nothing signs a token that every
	// KeySet refuses (a mislabelled curve, a symmetric algorithm).
	if _, err := verificationKey(key.Algorithm, key.Key); err != nil {
		return nil, err
	}
	if !isPrivateKey(key.Key) {
		return nil, fmt.Errorf("%w: %s signing needs a private key, got %T", ErrUnsupportedKey, key.Algorithm, key.Key)
	}
	hdrs := jwxjws.NewHeaders()
	if err := hdrs.Set(jwxjws.KeyIDKey, key.ID); err != nil {
		return nil, err
	}
	return hdrs, nil
}

// checkJWKKeyID refuses a jwk.Key whose own kid is set and differs from
// key.ID: jwx would sign with that kid, and a key set would register the key
// under a kid it does not carry.
func checkJWKKeyID(key Key) error {
	k, ok := key.Key.(jwk.Key)
	if !ok {
		return nil
	}
	if kid := k.KeyID(); kid != "" && kid != key.ID {
		return fmt.Errorf("%w: jwk.Key has kid %q, key ID is %q",
			ErrKeyMismatch, truncate(kid, maxQuotedKeyID), truncate(key.ID, maxQuotedKeyID))
	}
	return nil
}

// KeySet holds verification keys indexed by kid. It is immutable and safe for
// concurrent use: it keeps its own copy of each public key, and Key returns
// another copy. It implements jws.KeyProvider, so it also works with
// jws.WithKeyProvider and jwt.WithKeyProvider. Those routes run only the key
// selection in FetchKeys, which also verifies a token without a kid with the
// default key. They skip the checks that Verify and ParseJWT add: the
// canonical form, the "typ" rules, the payload and "exp" checks and the claim
// option limits.
//
// Give each key in a set one purpose: signing through Sign and SignJWT only.
// Verify tells a signed body from a JWT by "typ" and kid, so an untyped JWT
// with a kid, signed by the same key outside this package, passes Verify.
type KeySet struct {
	keys       map[string]Key
	defaultKID string
}

// KeySetOption configures a KeySet.
type KeySetOption func(*KeySet)

// WithDefaultKeyID names the key that verifies tokens without a "kid" header.
// Use it to keep accepting tokens from issuers that do not send a kid yet.
// A token whose kid is not in the set never falls back to this key.
func WithDefaultKeyID(kid string) KeySetOption {
	return func(s *KeySet) {
		s.defaultKID = kid
	}
}

// NewKeySet builds a KeySet. Each key needs a unique non-empty ID and one of
// ES256, ES384, ES512, ML-DSA-44, ML-DSA-65 or ML-DSA-87, with a key of the
// matching type, curve or parameter set. Symmetric algorithms are refused:
// a shared secret does not belong in a set of public keys.
func NewKeySet(keys []Key, opts ...KeySetOption) (*KeySet, error) {
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: no keys", ErrInvalidKeySet)
	}

	s := &KeySet{keys: make(map[string]Key, len(keys))}
	for _, opt := range opts {
		opt(s)
	}

	for i, k := range keys {
		if k.ID == "" {
			return nil, fmt.Errorf("%w: key %d has no ID", ErrInvalidKeySet, i)
		}
		if _, dup := s.keys[k.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate key ID %q", ErrInvalidKeySet, k.ID)
		}
		if err := checkJWKKeyID(k); err != nil {
			return nil, err
		}
		pub, err := verificationKey(k.Algorithm, k.Key)
		if err != nil {
			return nil, fmt.Errorf("key %q: %w", k.ID, err)
		}
		s.keys[k.ID] = Key{ID: k.ID, Algorithm: k.Algorithm, Key: pub}
	}

	if s.defaultKID != "" {
		if _, ok := s.keys[s.defaultKID]; !ok {
			return nil, fmt.Errorf("%w: default key ID %q is not in the set", ErrInvalidKeySet, s.defaultKID)
		}
	}
	return s, nil
}

// Key returns the key registered for kid. Its Key field is a copy of the
// public key, so changing it does not change the set.
func (s *KeySet) Key(kid string) (Key, bool) {
	k, ok := s.keys[kid]
	if !ok {
		return Key{}, false
	}
	pub, err := copyPublicKey(k.Key)
	if err != nil {
		// Unreachable: NewKeySet stored a key that copies.
		return Key{}, false
	}
	k.Key = pub
	return k, true
}

// KeyIDs returns the key IDs in the set, sorted.
func (s *KeySet) KeyIDs() []string {
	ids := make([]string, 0, len(s.keys))
	for id := range s.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// FetchKeys implements jws.KeyProvider. It reads "kid" and "alg" from the
// protected header only, picks the key for that kid (or the default key when
// there is no kid), and refuses a token whose alg differs from that key's.
// It also refuses a token with a "crit" header: this package understands no
// header extension, and RFC 7515, section 4.1.11 says to reject a token that
// marks one critical. jwx does not check "crit" itself. A "b64" header
// (RFC 7797 unencoded payload) is refused too, because jwx honors it even
// without "crit". The sink gets a copy of the key, so it cannot change the set.
func (s *KeySet) FetchKeys(_ context.Context, sink jwxjws.KeySink, sig *jwxjws.Signature, _ *jwxjws.Message) error {
	hdr := sig.ProtectedHeaders()
	if _, present := hdr.Get(jwxjws.CriticalKey); present {
		return fmt.Errorf("%w: unsupported critical header", ErrInvalidToken)
	}
	if _, present := hdr.Get(b64HeaderKey); present {
		return fmt.Errorf("%w: unsupported b64 header", ErrInvalidToken)
	}
	kid := hdr.KeyID()
	// A present but empty kid is looked up as "" and fails; only an absent
	// kid falls back to the default key.
	if _, present := hdr.Get(jwxjws.KeyIDKey); !present {
		if s.defaultKID == "" {
			return ErrMissingKeyID
		}
		kid = s.defaultKID
	}

	key, ok := s.keys[kid]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownKeyID, truncate(kid, maxQuotedKeyID))
	}
	if alg := hdr.Algorithm(); alg != key.Algorithm {
		return fmt.Errorf("%w: token alg %q, key %q is %s",
			ErrAlgorithmMismatch, truncate(alg.String(), maxQuotedKeyID), kid, key.Algorithm)
	}

	pub, err := copyPublicKey(key.Key)
	if err != nil {
		return err
	}
	sink.Key(key.Algorithm, pub)
	return nil
}

// Verify verifies a compact JWS against the set and returns its payload.
// The token must be the canonical compact form (see isCanonicalCompact); the
// JSON serializations are refused. An ML-DSA token then has one encoding. An
// ECDSA token has two: (r, N-s) verifies too, and refusing high-S would
// reject valid tokens, because Go's ecdsa.Sign does not normalize s. Key a
// replay or revocation store on "jti" or the decoded claims, not the token
// string. A token whose "typ" names a JWT is refused, also an explicitly
// typed one such as "at+jwt" (RFC 9068): verify it with ParseJWT, so an
// access token cannot pass as a signed body when one KeySet serves both
// (RFC 8725, section 3.11). A token without a kid fails with ErrMissingKeyID:
// Sign always sets one, and the default key is only for legacy JWTs, which go
// through ParseJWT, so a JWT that leaves "typ" out cannot pass as a body.
func (s *KeySet) Verify(compact []byte) ([]byte, error) {
	if !isCanonicalCompact(compact) {
		return nil, fmt.Errorf("%w: not a canonical compact JWS", ErrInvalidToken)
	}
	typ, hasKID, ok := protectedTypeAndKID(compact)
	if !ok || isJWTType(typ) || isExplicitJWTType(typ) {
		return nil, fmt.Errorf("%w: a JWT goes through ParseJWT", ErrInvalidToken)
	}
	if !hasKID {
		return nil, fmt.Errorf("%w: Verify needs a kid; a legacy JWT goes through ParseJWT", ErrMissingKeyID)
	}
	return jwxjws.Verify(compact, jwxjws.WithKeyProvider(s), jwxjws.WithCompact())
}

// MaxAcceptableSkew is the largest jwt.WithAcceptableSkew that ParseJWT
// accepts, enough for clock drift between issuer and verifier.
const MaxAcceptableSkew = 5 * time.Minute

// MaxTruncation is the largest jwt.WithTruncation that ParseJWT accepts, the
// jwx default. jwx truncates both the clock and the claim, so a larger value
// would widen the "exp", "nbf" and "iat" checks past MaxAcceptableSkew.
const MaxTruncation = time.Second

// ParseJWT verifies a compact JWT against the set and validates its claims.
// opts are claim checks, for example jwt.WithIssuer and jwt.WithAudience.
// The caller cannot loosen the checks: signature verification cannot be
// turned off, the default "exp", "nbf" and "iat" checks cannot be reset, the
// clock cannot be replaced (jwt.WithClock fails with ErrInvalidOption), and
// jwt.WithAcceptableSkew must be 0 to MaxAcceptableSkew and
// jwt.WithTruncation at most MaxTruncation (else ErrInvalidOption). jwt.Parse checks "exp", "nbf" and "iat" when present
// but does not require "exp"; add jwt.WithRequiredClaim("exp") for that.
//
// On top of what jwt.Parse with the set as key provider does, ParseJWT:
//   - accepts only the canonical compact form (see isCanonicalCompact), so
//     an ML-DSA token has one encoding; an ECDSA token stays malleable (see
//     Verify), so key a replay store on "jti", not the token string;
//   - requires the payload to be a JSON object that jwx reads as claims: not
//     a JWS or JWE in JSON form, so a token nested in the payload is not
//     verified and unwrapped by jwt.Parse in place of the outer token, and
//     not a JWK or JWK set (a "kty" or "keys" member and no "aud");
//   - refuses an "exp" that jwx reads as unset (Unix time 0, or the zero
//     time.Time), so a token with "exp": 0 cannot pass
//     jwt.WithRequiredClaim("exp") and never expire;
//   - requires "typ" to be JWT (case-insensitive, "application/jwt" too) on
//     tokens that carry a kid, so a JWS made with Sign for another purpose
//     cannot pass as a JWT (RFC 8725, section 3.11). A token without a kid,
//     verified with the default key, may leave "typ" out, as tokens from
//     issuers that predate this package do. Explicitly typed JWTs ("typ"
//     ending in "+jwt", such as "at+jwt") are not supported and fail.
func (s *KeySet) ParseJWT(token []byte, opts ...jwt.ValidateOption) (jwt.Token, error) {
	if !isCanonicalCompact(token) {
		return nil, fmt.Errorf("%w: not a canonical compact JWS", ErrInvalidToken)
	}
	if !hasJSONObjectPayload(token) {
		return nil, fmt.Errorf("%w: payload is not a JSON object", ErrInvalidToken)
	}
	parseOpts := make([]jwt.ParseOption, 0, len(opts)+4)
	for _, opt := range opts {
		if err := checkValidateOption(opt); err != nil {
			return nil, err
		}
		parseOpts = append(parseOpts, opt)
	}
	// jwt.Validate keeps the last WithResetValidators it sees, so pinning it
	// after opts keeps the default exp, nbf and iat checks.
	parseOpts = append(parseOpts,
		jwt.WithKeyProvider(typedJWTProvider{set: s}),
		jwt.WithVerify(true),
		jwt.WithValidate(true),
		jwt.WithResetValidators(false),
	)
	tok, err := jwt.Parse(token, parseOpts...)
	if err != nil {
		return nil, err
	}
	// jwx skips the expiry check when "exp" is the zero time.Time or 0
	// seconds after the epoch (also 0.5 or 0e0), as if it were unset, even
	// under jwt.WithRequiredClaim("exp"). Such a token would never expire.
	if _, present := tok.Get(jwt.ExpirationKey); present && (tok.Expiration().IsZero() || tok.Expiration().Unix() == 0) {
		return nil, fmt.Errorf("%w: exp is a value jwx reads as no expiry", ErrInvalidToken)
	}
	return tok, nil
}

var (
	identClock = jwt.WithClock(nil).Ident()
	identSkew  = jwt.WithAcceptableSkew(0).Ident()
	identTrunc = jwt.WithTruncation(0).Ident()
)

// checkValidateOption refuses the options that would widen ParseJWT's time
// checks: a replaced clock, a skew outside 0 to MaxAcceptableSkew, or a
// truncation above MaxTruncation. jwx negates the skew for "nbf" and "iat",
// and -1 * math.MinInt64 wraps back to math.MinInt64, so a negative skew can
// turn those checks off.
func checkValidateOption(opt jwt.ValidateOption) error {
	switch opt.Ident() {
	case identClock:
		return fmt.Errorf("%w: jwt.WithClock", ErrInvalidOption)
	case identSkew:
		if skew, ok := opt.Value().(time.Duration); !ok || skew < 0 || skew > MaxAcceptableSkew {
			return fmt.Errorf("%w: jwt.WithAcceptableSkew(%v) is outside 0 to %v", ErrInvalidOption, opt.Value(), MaxAcceptableSkew)
		}
	case identTrunc:
		if trunc, ok := opt.Value().(time.Duration); !ok || trunc > MaxTruncation {
			return fmt.Errorf("%w: jwt.WithTruncation(%v) is above %v", ErrInvalidOption, opt.Value(), MaxTruncation)
		}
	}
	return nil
}

// hasJSONObjectPayload reports whether the payload segment of a canonical
// compact token decodes to a JSON object that jwt.Parse reads as claims. jwx
// reads some objects as another format: a JWS or JWE in JSON form, which it
// would verify or decrypt as a nested token, and a JWK or JWK set (a "kty" or
// "keys" member and no "aud"), which it fails with its own error.
func hasJSONObjectPayload(token []byte) bool {
	payload, err := base64.RawURLEncoding.DecodeString(string(bytes.Split(token, []byte{'.'})[1]))
	if err != nil {
		return false
	}
	if f := jwx.GuessFormat(payload); f != jwx.JWT && f != jwx.UnknownFormat {
		return false
	}
	var claims map[string]json.RawMessage
	return json.Unmarshal(payload, &claims) == nil && claims != nil
}

// protectedTypeAndKID returns the "typ" of a canonical compact token's
// protected header ("" when it has none) and whether it has a "kid". ok is
// false when the header does not decode to a JSON object or its "typ" is not
// a string.
func protectedTypeAndKID(compact []byte) (typ string, hasKID, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(string(bytes.Split(compact, []byte{'.'})[0]))
	if err != nil {
		return "", false, false
	}
	var hdr map[string]json.RawMessage
	if json.Unmarshal(raw, &hdr) != nil || hdr == nil {
		return "", false, false
	}
	_, hasKID = hdr["kid"]
	v, found := hdr["typ"]
	if !found {
		return "", hasKID, true
	}
	err = json.Unmarshal(v, &typ)
	return typ, hasKID, err == nil
}

// typedJWTProvider adds the "typ" check of ParseJWT to the set's key selection.
type typedJWTProvider struct {
	set *KeySet
}

func (p typedJWTProvider) FetchKeys(ctx context.Context, sink jwxjws.KeySink, sig *jwxjws.Signature, msg *jwxjws.Message) error {
	hdr := sig.ProtectedHeaders()
	_, hasKID := hdr.Get(jwxjws.KeyIDKey)
	typ, hasTyp := hdr.Get(jwxjws.TypeKey)
	if hasTyp || hasKID {
		t, _ := typ.(string)
		if !isJWTType(t) {
			return fmt.Errorf("%w: typ %q is not JWT", ErrInvalidToken, truncate(t, maxQuotedKeyID))
		}
	}
	return p.set.FetchKeys(ctx, sink, sig, msg)
}

// isExplicitJWTType reports whether typ is an explicitly typed JWT, a media
// type ending in "+jwt" such as "at+jwt" (RFC 8725, section 3.11). Only
// Verify refuses these; ParseJWT keeps its own "typ" rule.
func isExplicitJWTType(typ string) bool {
	return len(typ) > len("+jwt") && strings.EqualFold(typ[len(typ)-len("+jwt"):], "+jwt")
}

// isJWTType reports whether typ names a JWT, per RFC 7515 section 4.1.9
// (case-insensitive, "application/" prefix optional).
func isJWTType(typ string) bool {
	return strings.EqualFold(typ, "JWT") || strings.EqualFold(typ, "application/jwt")
}

// b64HeaderKey is the RFC 7797 "b64" header, which jwx v2 has no constant for.
const b64HeaderKey = "b64"

// isCanonicalCompact reports whether token is three dot-separated segments,
// each the unpadded base64url encoding of its own bytes. jwx decodes segments
// leniently (it skips newlines and accepts "=" padding and non-zero padding
// bits) and verifies their re-encoding, so without this check one signed
// token has many spellings. It does not stop ECDSA signature malleability
// (see Verify). The JSON serializations fail it, since "{" is not base64url.
func isCanonicalCompact(token []byte) bool {
	segments := bytes.Split(token, []byte{'.'})
	if len(segments) != 3 {
		return false
	}
	for _, seg := range segments {
		decoded, err := base64.RawURLEncoding.DecodeString(string(seg))
		if err != nil || base64.RawURLEncoding.EncodeToString(decoded) != string(seg) {
			return false
		}
	}
	return true
}

// verificationKey checks that key fits alg and returns its public key.
func verificationKey(alg jwa.SignatureAlgorithm, key any) (any, error) {
	switch alg {
	case MLDSA44, MLDSA65, MLDSA87:
		pub, err := mldsaPublicKey(key)
		if err != nil {
			return nil, err
		}
		if err := checkParameters(alg, pub); err != nil {
			return nil, err
		}
		return copyPublicKey(pub)
	case jwa.ES256, jwa.ES384, jwa.ES512:
		return ecdsaPublicKey(alg, key)
	default:
		return nil, fmt.Errorf("%w: %q is not allowed in a key set", ErrUnsupportedAlgorithm, alg.String())
	}
}

var ecdsaCurves = map[jwa.SignatureAlgorithm]elliptic.Curve{
	jwa.ES256: elliptic.P256(),
	jwa.ES384: elliptic.P384(),
	jwa.ES512: elliptic.P521(),
}

// ecdsaPublicKey accepts an ECDSA private or public key, raw or as a jwk.Key,
// checks its curve against alg and its point, and returns a copy of the
// public key that shares no memory with the caller's key.
func ecdsaPublicKey(alg jwa.SignatureAlgorithm, key any) (*ecdsa.PublicKey, error) {
	if k, ok := key.(jwk.Key); ok {
		if keyAlg := k.Algorithm().String(); keyAlg != "" && keyAlg != alg.String() {
			return nil, fmt.Errorf("%w: jwk.Key is for %s, registered as %s", ErrKeyMismatch, keyAlg, alg)
		}
		var raw any
		if err := k.Raw(&raw); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrUnsupportedKey, err)
		}
		key = raw
	}

	var pub *ecdsa.PublicKey
	switch k := key.(type) {
	case *ecdsa.PublicKey:
		pub = k
	case *ecdsa.PrivateKey:
		if k != nil {
			pub = &k.PublicKey
		}
	default:
		return nil, fmt.Errorf("%w: %s needs an ECDSA key, got %T", ErrUnsupportedKey, alg, key)
	}
	if pub == nil || pub.Curve == nil || pub.X == nil || pub.Y == nil {
		return nil, fmt.Errorf("%w: %s key has no curve point", ErrUnsupportedKey, alg)
	}
	if pub.Curve != ecdsaCurves[alg] {
		return nil, fmt.Errorf("%w: %s needs curve %s", ErrKeyMismatch, alg, ecdsaCurves[alg].Params().Name)
	}
	cp, err := copyPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("%w: %s key: %w", ErrUnsupportedKey, alg, err)
	}
	return cp.(*ecdsa.PublicKey), nil
}

// copyPublicKey returns a deep copy of an *ecdsa.PublicKey or *mldsa.PublicKey,
// rebuilt from its encoding so it shares no memory with key. For ECDSA the
// round trip also checks that the point is on the curve.
func copyPublicKey(key any) (any, error) {
	switch k := key.(type) {
	case *ecdsa.PublicKey:
		raw, err := k.Bytes()
		if err != nil {
			return nil, err
		}
		return ecdsa.ParseUncompressedPublicKey(k.Curve, raw)
	case *mldsa.PublicKey:
		return mldsa.NewPublicKey(k.Parameters(), k.Bytes())
	default:
		return nil, fmt.Errorf("%w: cannot copy %T", ErrUnsupportedKey, key)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
