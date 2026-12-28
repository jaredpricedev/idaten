package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"muster/internal/config"
)

func seg(v any) string { b, _ := json.Marshal(v); return b64.EncodeToString(b) }

func signRS(t testing.TB, k *rsa.PrivateKey, hdr, body map[string]any) string {
	in := seg(hdr) + "." + seg(body)
	sum := sha256.Sum256([]byte(in))
	var sig []byte
	var err error
	if hdr["alg"] == "PS256" {
		sig, err = rsa.SignPSS(rand.Reader, k, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	} else {
		sig, err = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	}
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + b64.EncodeToString(sig)
}

func signES(t testing.TB, k *ecdsa.PrivateKey, hdr, body map[string]any) string {
	in := seg(hdr) + "." + seg(body)
	sum := sha256.Sum256([]byte(in))
	r, s, err := ecdsa.Sign(rand.Reader, k, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return in + "." + b64.EncodeToString(sig)
}

func TestForgedTokens(t *testing.T) {
	good, _ := rsa.GenerateKey(rand.Reader, 2048)
	evil, _ := rsa.GenerateKey(rand.Reader, 2048)
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p := newProvider(config.OIDC{Issuer: "https://kc.test/realms/m", ClientID: "muster"})
	p.keys = []*pubKey{{kid: "rsa", key: &good.PublicKey}, {kid: "ec", key: &ec.PublicKey}, {kid: "rs-only", alg: "RS256", key: &good.PublicKey}}
	p.keysAt, p.refetch = time.Now(), time.Now() // no network
	now := time.Now()
	claimsWith := func(change map[string]any) map[string]any {
		c := map[string]any{"iss": "https://kc.test/realms/m", "aud": "muster", "sub": "u1", "nonce": "n1", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()}
		for k, v := range change {
			if v == nil {
				delete(c, k)
			} else {
				c[k] = v
			}
		}
		return c
	}
	hdr := func(alg, kid string) map[string]any { return map[string]any{"alg": alg, "kid": kid} }
	check := func(tok, access string) error {
		j, err := p.verify(context.Background(), tok)
		if err != nil {
			return err
		}
		return j.checkID("https://kc.test/realms/m", "muster", "n1", access, now)
	}
	atHash := func(a string) string { s := sha256.Sum256([]byte(a)); return b64.EncodeToString(s[:16]) }

	for name, tok := range map[string]string{
		"RS256":                  signRS(t, good, hdr("RS256", "rsa"), claimsWith(nil)),
		"PS256":                  signRS(t, good, hdr("PS256", "rsa"), claimsWith(nil)),
		"ES256":                  signES(t, ec, hdr("ES256", "ec"), claimsWith(nil)),
		"audience list with azp": signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"aud": []string{"muster", "account"}, "azp": "muster"})),
		"expired within skew":    signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"exp": now.Add(-30 * time.Second).Unix()})),
		"at_hash":                signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"at_hash": atHash("access")})),
	} {
		if err := check(tok, "access"); err != nil {
			t.Errorf("%s should be accepted: %v", name, err)
		}
	}

	der, _ := x509.MarshalPKIXPublicKey(&good.PublicKey)
	hs := seg(hdr("HS256", "rsa")) + "." + seg(claimsWith(nil))
	mac := hmac.New(sha256.New, der)
	mac.Write([]byte(hs))
	valid := signRS(t, good, hdr("RS256", "rsa"), claimsWith(nil))
	parts := strings.Split(valid, ".")

	bad := map[string]string{
		"alg none":                 seg(hdr("none", "rsa")) + "." + seg(claimsWith(nil)) + ".",
		"alg None":                 seg(hdr("None", "rsa")) + "." + seg(claimsWith(nil)) + ".",
		"HS256 keyed with public":  hs + "." + b64.EncodeToString(mac.Sum(nil)),
		"wrong key":                signRS(t, evil, hdr("RS256", "rsa"), claimsWith(nil)),
		"unknown kid":              signRS(t, good, hdr("RS256", "other"), claimsWith(nil)),
		"ES header on RSA key":     signRS(t, good, hdr("ES256", "rsa"), claimsWith(nil)),
		"RS header on EC key":      signES(t, ec, hdr("RS256", "ec"), claimsWith(nil)),
		"PS256 on an RS256 key":    signRS(t, good, hdr("PS256", "rs-only"), claimsWith(nil)),
		"changed claims":           parts[0] + "." + seg(claimsWith(map[string]any{"sub": "admin"})) + "." + parts[2],
		"no signature":             parts[0] + "." + parts[1] + ".",
		"critical header":          signRS(t, good, map[string]any{"alg": "RS256", "kid": "rsa", "crit": []string{"x"}}, claimsWith(nil)),
		"wrong issuer":             signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"iss": "https://kc.test/realms/m/"})),
		"wrong audience":           signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"aud": "other"})),
		"other azp":                signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"azp": "other"})),
		"many audiences no azp":    signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"aud": []string{"muster", "account"}})),
		"expired":                  signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"exp": now.Add(-2 * time.Minute).Unix()})),
		"no expiry":                signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"exp": nil})),
		"issued in the future":     signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"iat": now.Add(5 * time.Minute).Unix()})),
		"not yet valid":            signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"nbf": now.Add(5 * time.Minute).Unix()})),
		"wrong nonce":              signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"nonce": "n2"})),
		"no nonce":                 signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"nonce": nil})),
		"no subject":               signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"sub": nil})),
		"at_hash of another token": signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"at_hash": atHash("stolen")})),
		"logout token as id token": signRS(t, good, hdr("RS256", "rsa"), claimsWith(map[string]any{"events": map[string]any{logoutEvent: map[string]any{}}})),
	}
	for name, tok := range bad {
		if err := check(tok, "access"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	logout := func(change map[string]any) error {
		c := claimsWith(map[string]any{"nonce": nil, "sid": "s1", "jti": "j1", "events": map[string]any{logoutEvent: map[string]any{}}})
		for k, v := range change {
			if v == nil {
				delete(c, k)
			} else {
				c[k] = v
			}
		}
		j, err := p.verify(context.Background(), signRS(t, good, hdr("RS256", "rsa"), c))
		if err != nil {
			return err
		}
		return j.checkLogout("https://kc.test/realms/m", "muster", now)
	}
	if err := logout(nil); err != nil {
		t.Errorf("valid logout token refused: %v", err)
	}
	for name, ch := range map[string]map[string]any{
		"nonce":        {"nonce": "n1"},
		"no events":    {"events": nil},
		"wrong event":  {"events": map[string]any{"other": map[string]any{}}},
		"no sid, sub":  {"sid": nil, "sub": nil},
		"no jti":       {"jti": nil},
		"old":          {"iat": now.Add(-time.Hour).Unix(), "exp": nil},
		"other client": {"aud": "other"},
	} {
		if logout(ch) == nil {
			t.Errorf("logout token with %s was accepted", name)
		}
	}
}

func TestLocalPath(t *testing.T) {
	for in, want := range map[string]string{
		"/t/platform/c/general?x=1#y": "/t/platform/c/general?x=1#y", "": "/", "//evil.example": "/", "/\\evil.example": "/",
		"https://evil.example": "/", "javascript:alert(1)": "/", "/\t/evil.example": "/", "/ok\r\nSet-Cookie: x": "/", "evil": "/",
	} {
		if got := localPath(in); got != want {
			t.Errorf("localPath(%q) = %q, want %q", in, got, want)
		}
	}
}
