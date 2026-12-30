package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"idaten/internal/config"
	"idaten/internal/core"
)

const (
	metadataTTL  = time.Hour
	refetchEvery = 10 * time.Second // limit on refetches caused by an unknown key id
	failureHold  = 3 * time.Second  // do not hammer a provider that just failed
)

var errUnreachable = errors.New("the sign-in service cannot be reached")

type metadata struct {
	Issuer     string `json:"issuer"`
	Authorize  string `json:"authorization_endpoint"`
	Token      string `json:"token_endpoint"`
	JWKS       string `json:"jwks_uri"`
	EndSession string `json:"end_session_endpoint"`
}

// provider is the OpenID Connect client: discovery, signing keys and the token endpoint. Its caches are per pod
// and can be rebuilt at any time, so no other pod needs them.
type provider struct {
	cfg config.OIDC

	mu       sync.Mutex
	client   *http.Client
	meta     *metadata
	metaAt   time.Time
	failAt   time.Time
	failErr  error
	keys     []*pubKey
	keysAt   time.Time
	refetch  time.Time
	nowClock func() time.Time
}

func newProvider(cfg config.OIDC) *provider { return &provider{cfg: cfg, nowClock: time.Now} }

// httpClient is built on first use, so a missing CA file is a sign-in error and not a crash loop. Caller holds mu.
func (p *provider) httpClient() (*http.Client, error) {
	if p.client == nil {
		c, err := core.TrustedClient(p.cfg.CAFile, 7*time.Second)
		if err != nil {
			return nil, fmt.Errorf("IDATEN_OIDC_CA_FILE: %w", err)
		}
		// A redirect could carry the client secret somewhere else.
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		p.client = c
	}
	return p.client, nil
}

// server rewrites a provider URL for calls made from inside the cluster.
func (p *provider) server(u string) string {
	in := p.cfg.InternalURL
	if in == "" {
		return u
	}
	iu, err := url.Parse(in)
	if err != nil {
		return u
	}
	if iu.Path == "" { // only a host was given: keep the path the provider published
		if pu, err := url.Parse(u); err == nil {
			pu.Scheme, pu.Host = iu.Scheme, iu.Host
			return pu.String()
		}
		return u
	}
	if rest, ok := strings.CutPrefix(u, p.cfg.Issuer); ok {
		return in + rest
	}
	return u
}

// browser undoes server for URLs a browser must follow, in case the provider derived them from our internal request.
func (p *provider) browser(u string) string {
	if in := p.cfg.InternalURL; in != "" {
		if rest, ok := strings.CutPrefix(u, in); ok {
			if iu, err := url.Parse(in); err == nil && iu.Path == "" {
				if pu, err := url.Parse(p.cfg.Issuer); err == nil {
					return pu.Scheme + "://" + pu.Host + rest
				}
			}
			return p.cfg.Issuer + rest
		}
	}
	return u
}

func (p *provider) getJSON(ctx context.Context, u string, into any) error {
	cl, err := p.httpClient()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	res, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", errUnreachable, err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("%w: %s answered %s", errUnreachable, u, res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(into)
}

func (p *provider) metadata(ctx context.Context) (*metadata, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.metadataLocked(ctx)
}

func (p *provider) metadataLocked(ctx context.Context) (*metadata, error) {
	now := p.nowClock()
	if p.meta != nil && now.Sub(p.metaAt) < metadataTTL {
		return p.meta, nil
	}
	if now.Sub(p.failAt) < failureHold {
		if p.meta != nil {
			return p.meta, nil
		}
		return nil, p.failErr
	}
	m := &metadata{}
	base := p.cfg.InternalURL
	if base == "" {
		base = p.cfg.Issuer
	} else if iu, err := url.Parse(base); err == nil && iu.Path == "" {
		base = p.server(p.cfg.Issuer)
	}
	err := p.getJSON(context.WithoutCancel(ctx), base+"/.well-known/openid-configuration", m)
	if err == nil && m.Issuer != p.cfg.Issuer {
		err = fmt.Errorf("the provider calls itself %q but IDATEN_OIDC_ISSUER is %q; they must be identical", m.Issuer, p.cfg.Issuer)
	}
	if err == nil && (m.Authorize == "" || m.Token == "" || m.JWKS == "") {
		err = errors.New("the provider's discovery document is incomplete")
	}
	if err != nil {
		p.failAt, p.failErr = now, err
		if p.meta != nil { // keep working from the last good copy
			return p.meta, nil
		}
		return nil, err
	}
	p.meta, p.metaAt = m, now
	return m, nil
}

func (p *provider) loadKeys(ctx context.Context) error {
	m, err := p.metadataLocked(ctx)
	if err != nil {
		return err
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := p.getJSON(context.WithoutCancel(ctx), p.server(m.JWKS), &set); err != nil {
		return err
	}
	var keys []*pubKey
	for _, k := range set.Keys {
		if pk, err := k.public(); err == nil {
			keys = append(keys, pk)
		}
	}
	if len(keys) == 0 {
		return errors.New("the provider published no usable signing keys")
	}
	p.keys, p.keysAt = keys, p.nowClock()
	return nil
}

func (p *provider) find(kid, alg string) *pubKey {
	var found []*pubKey
	for _, k := range p.keys {
		if k.fits(alg) && (kid == "" || k.kid == kid) {
			found = append(found, k)
		}
	}
	if len(found) != 1 {
		return nil
	}
	return found[0]
}

// key returns the signing key for a token. An unknown key id causes one refetch, at most every ten seconds,
// which is how key rotation is picked up.
func (p *provider) key(ctx context.Context, kid, alg string) (*pubKey, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fresh := false
	if p.keys == nil || p.nowClock().Sub(p.keysAt) >= metadataTTL {
		if err := p.loadKeys(ctx); err != nil && p.keys == nil {
			return nil, err
		}
		fresh = true
	}
	if k := p.find(kid, alg); k != nil {
		return k, nil
	}
	if !fresh && p.nowClock().Sub(p.refetch) >= refetchEvery {
		p.refetch = p.nowClock()
		if err := p.loadKeys(ctx); err != nil {
			return nil, err
		}
		if k := p.find(kid, alg); k != nil {
			return k, nil
		}
	}
	return nil, errors.New("the token was signed with a key the provider does not publish")
}

// verify checks a token's signature; the caller then checks its claims.
func (p *provider) verify(ctx context.Context, token string) (*jws, error) {
	t, err := parseJWS(token)
	if err != nil {
		return nil, err
	}
	k, err := p.key(ctx, t.kid, t.alg)
	if err != nil {
		return nil, err
	}
	if err := t.verify(k); err != nil {
		return nil, fmt.Errorf("token signature is wrong: %w", err)
	}
	return t, nil
}

type tokens struct {
	Access  string `json:"access_token"`
	ID      string `json:"id_token"`
	Refresh string `json:"refresh_token"`
}

// oauthError is a refusal from the token endpoint.
type oauthError struct {
	Code string `json:"error"`
	Desc string `json:"error_description"`
}

func (e *oauthError) Error() string { return "token endpoint refused: " + e.Code + " " + e.Desc }

func (p *provider) token(ctx context.Context, form url.Values) (*tokens, error) {
	p.mu.Lock()
	m, err := p.metadataLocked(ctx)
	var cl *http.Client
	if err == nil {
		cl, err = p.httpClient()
	}
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if p.cfg.ClientSecret == "" {
		form.Set("client_id", p.cfg.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", p.server(m.Token), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if p.cfg.ClientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(p.cfg.ClientSecret)) // RFC 6749 section 2.3.1
	}
	res, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errUnreachable, err)
	}
	defer res.Body.Close()
	body := io.LimitReader(res.Body, 1<<20)
	if res.StatusCode != 200 {
		oe := &oauthError{}
		if json.NewDecoder(body).Decode(oe) == nil && oe.Code != "" && res.StatusCode < 500 {
			return nil, oe
		}
		return nil, fmt.Errorf("%w: token endpoint answered %s", errUnreachable, res.Status)
	}
	t := &tokens{}
	if err := json.NewDecoder(body).Decode(t); err != nil {
		return nil, fmt.Errorf("%w: bad token response: %v", errUnreachable, err)
	}
	return t, nil
}
