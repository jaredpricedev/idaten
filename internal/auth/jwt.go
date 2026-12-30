package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
)

const skew = 60 * time.Second

// algorithms is the allow list. Anything else, including "none" and the HMAC family, is refused.
var algorithms = map[string]struct {
	hash  crypto.Hash
	kty   string
	curve elliptic.Curve
	pss   bool
}{
	"RS256": {crypto.SHA256, "RSA", nil, false},
	"RS384": {crypto.SHA384, "RSA", nil, false},
	"RS512": {crypto.SHA512, "RSA", nil, false},
	"PS256": {crypto.SHA256, "RSA", nil, true},
	"ES256": {crypto.SHA256, "EC", elliptic.P256(), false},
	"ES384": {crypto.SHA384, "EC", elliptic.P384(), false},
}

func digest(h crypto.Hash, b []byte) []byte {
	switch h {
	case crypto.SHA384:
		s := sha512.Sum384(b)
		return s[:]
	case crypto.SHA512:
		s := sha512.Sum512(b)
		return s[:]
	}
	s := sha256.Sum256(b)
	return s[:]
}

type jwk struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Crv string `json:"crv"`
	N   string `json:"n"`
	E   string `json:"e"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type pubKey struct {
	kid, alg string
	key      crypto.PublicKey // *rsa.PublicKey or *ecdsa.PublicKey
}

var b64 = base64.RawURLEncoding

func (k jwk) public() (*pubKey, error) {
	if k.Use != "" && k.Use != "sig" {
		return nil, errors.New("not a signing key")
	}
	p := &pubKey{kid: k.Kid, alg: k.Alg}
	switch k.Kty {
	case "RSA":
		n, err1 := b64.DecodeString(k.N)
		e, err2 := b64.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			return nil, errors.New("bad RSA key")
		}
		pk := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if pk.N.BitLen() < 2048 || pk.E < 3 {
			return nil, errors.New("RSA key is too weak")
		}
		p.key = pk
	case "EC":
		var c elliptic.Curve
		switch k.Crv {
		case "P-256":
			c = elliptic.P256()
		case "P-384":
			c = elliptic.P384()
		default:
			return nil, fmt.Errorf("unsupported curve %q", k.Crv)
		}
		x, err1 := b64.DecodeString(k.X)
		y, err2 := b64.DecodeString(k.Y)
		size := (c.Params().BitSize + 7) / 8
		if err1 != nil || err2 != nil || len(x) != size || len(y) != size {
			return nil, errors.New("bad EC key")
		}
		pk, err := ecdsa.ParseUncompressedPublicKey(c, slices.Concat([]byte{4}, x, y)) // checks the point is on the curve
		if err != nil {
			return nil, err
		}
		p.key = pk
	default:
		return nil, fmt.Errorf("unsupported key type %q", k.Kty)
	}
	return p, nil
}

// fits reports whether the key may verify a signature made with alg.
func (p *pubKey) fits(alg string) bool {
	a, ok := algorithms[alg]
	if !ok || (p.alg != "" && p.alg != alg) {
		return false
	}
	switch k := p.key.(type) {
	case *rsa.PublicKey:
		return a.kty == "RSA"
	case *ecdsa.PublicKey:
		return a.kty == "EC" && k.Curve == a.curve
	}
	return false
}

type jws struct {
	alg, kid  string
	signed    []byte
	signature []byte
	claims    claims
}

// parseJWS splits a compact token and checks its header. Nothing in it is trusted until verify succeeds.
func parseJWS(token string) (*jws, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 64<<10 {
		return nil, errors.New("not a signed token")
	}
	hdr, err := b64.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("bad token header")
	}
	var h struct {
		Alg  string          `json:"alg"`
		Kid  string          `json:"kid"`
		Crit json.RawMessage `json:"crit"`
	}
	if err := json.Unmarshal(hdr, &h); err != nil {
		return nil, errors.New("bad token header")
	}
	if _, ok := algorithms[h.Alg]; !ok {
		return nil, fmt.Errorf("signature algorithm %q is not allowed", h.Alg)
	}
	if h.Crit != nil {
		return nil, errors.New("token has critical extensions this server does not understand")
	}
	body, err1 := b64.DecodeString(parts[1])
	sig, err2 := b64.DecodeString(parts[2])
	if err1 != nil || err2 != nil {
		return nil, errors.New("bad token encoding")
	}
	t := &jws{alg: h.Alg, kid: h.Kid, signed: []byte(parts[0] + "." + parts[1]), signature: sig}
	d := json.NewDecoder(strings.NewReader(string(body)))
	d.UseNumber()
	if err := d.Decode(&t.claims); err != nil || t.claims == nil {
		return nil, errors.New("bad token claims")
	}
	return t, nil
}

func (t *jws) verify(p *pubKey) error {
	if !p.fits(t.alg) {
		return errors.New("signing key does not match the token algorithm")
	}
	a := algorithms[t.alg]
	sum := digest(a.hash, t.signed)
	switch k := p.key.(type) {
	case *rsa.PublicKey:
		if a.pss {
			return rsa.VerifyPSS(k, a.hash, sum, t.signature, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		}
		return rsa.VerifyPKCS1v15(k, a.hash, sum, t.signature)
	case *ecdsa.PublicKey:
		n := (k.Curve.Params().BitSize + 7) / 8
		if len(t.signature) != 2*n || !ecdsa.Verify(k, sum, new(big.Int).SetBytes(t.signature[:n]), new(big.Int).SetBytes(t.signature[n:])) {
			return errors.New("bad signature")
		}
		return nil
	}
	return errors.New("unsupported key")
}

type claims map[string]any

// lookup finds a claim by name, or by dotted path such as resource_access.idaten.roles.
func (c claims) lookup(path string) (any, bool) {
	if v, ok := c[path]; ok {
		return v, true
	}
	var cur any = map[string]any(c)
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[part]; !ok {
			return nil, false
		}
	}
	return cur, true
}
func (c claims) str(path string) string {
	v, _ := c.lookup(path)
	s, _ := v.(string)
	return s
}

// list reads a claim that may be one value or an array of values.
func (c claims) list(path string) []string {
	v, ok := c.lookup(path)
	if !ok {
		return nil
	}
	items, isArr := v.([]any)
	if !isArr {
		items = []any{v}
	}
	var out []string
	for _, it := range items {
		switch x := it.(type) {
		case string:
			if x != "" {
				out = append(out, x)
			}
		case json.Number:
			out = append(out, x.String())
		case bool:
			out = append(out, fmt.Sprint(x))
		}
	}
	return out
}
func (c claims) time(name string) (time.Time, bool) {
	n, ok := c[name].(json.Number)
	if !ok {
		return time.Time{}, false
	}
	f, err := n.Float64()
	if err != nil || f <= 0 || f > 1e12 {
		return time.Time{}, false
	}
	return time.Unix(int64(f), 0), true
}

// checkIssued checks issuer, audience and the time window shared by ID and logout tokens.
func (c claims) checkIssued(issuer, client string, now time.Time, needExp bool) error {
	if c.str("iss") != issuer {
		return fmt.Errorf("token issuer %q is not %q", c.str("iss"), issuer)
	}
	aud := c.list("aud")
	if !slices.Contains(aud, client) {
		return errors.New("token was not issued for this client")
	}
	azp, hasAzp := c["azp"]
	if (hasAzp && azp != client) || (len(aud) > 1 && !hasAzp) {
		return errors.New("token was authorized for a different client")
	}
	if exp, ok := c.time("exp"); ok {
		if !now.Before(exp.Add(skew)) {
			return errors.New("token has expired; check that server clocks agree")
		}
	} else if needExp {
		return errors.New("token has no expiry")
	}
	iat, ok := c.time("iat")
	if !ok || iat.After(now.Add(skew)) {
		return errors.New("token issue time is missing or in the future; check that server clocks agree")
	}
	if nbf, ok := c.time("nbf"); ok && nbf.After(now.Add(skew)) {
		return errors.New("token is not valid yet")
	}
	return nil
}

// checkID validates a verified ID token. nonce is empty for tokens from a refresh, which carry none.
func (t *jws) checkID(issuer, client, nonce, accessToken string, now time.Time) error {
	c := t.claims
	if err := c.checkIssued(issuer, client, now, true); err != nil {
		return err
	}
	if c.str("sub") == "" {
		return errors.New("token has no subject")
	}
	if _, ok := c["events"]; ok {
		return errors.New("a logout token is not an ID token")
	}
	if nonce != "" && c.str("nonce") != nonce {
		return errors.New("token nonce does not match this sign-in")
	}
	if want, ok := c["at_hash"]; ok && accessToken != "" {
		sum := digest(algorithms[t.alg].hash, []byte(accessToken))
		if want != b64.EncodeToString(sum[:len(sum)/2]) {
			return errors.New("access token does not match the ID token")
		}
	}
	return nil
}

const logoutEvent = "http://schemas.openid.net/event/backchannel-logout"

// checkLogout validates a verified back-channel logout token (OpenID Connect Back-Channel Logout 1.0, section 2.6).
func (t *jws) checkLogout(issuer, client string, now time.Time) error {
	c := t.claims
	if err := c.checkIssued(issuer, client, now, false); err != nil {
		return err
	}
	if iat, _ := c.time("iat"); now.Sub(iat) > 5*time.Minute {
		return errors.New("logout token is too old")
	}
	events, _ := c["events"].(map[string]any)
	if _, ok := events[logoutEvent].(map[string]any); !ok {
		return errors.New("not a logout token")
	}
	if _, ok := c["nonce"]; ok {
		return errors.New("a logout token must not carry a nonce")
	}
	if c.str("sub") == "" && c.str("sid") == "" {
		return errors.New("logout token names no session or person")
	}
	if c.str("jti") == "" {
		return errors.New("logout token has no id")
	}
	return nil
}
