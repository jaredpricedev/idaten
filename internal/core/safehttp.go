package core

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

var blockedNets = func() (p []netip.Prefix) {
	for _, s := range []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4", "::/128", "::1/128", "64:ff9b::/96", "fc00::/7", "fe80::/10", "ff00::/8",
		"::/96", "64:ff9b:1::/48", "2001::/32", "2002::/16", "fec0::/10"} { // the last five can carry or stand for an internal IPv4 address
		p = append(p, netip.MustParsePrefix(s))
	}
	return
}()

// ErrInternalAddress means a URL that a person supplied led to an address inside the network.
var ErrInternalAddress = errors.New("that is an internal address; an admin can allow the host in MUSTER_ALLOWED_INTERNAL_HOSTS")

// internalAddress reports whether ip is off limits to URLs that people supply. A zone such as %eth0 is dropped first,
// because a prefix never contains an address with a zone.
func (a *App) internalAddress(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	in := func(p netip.Prefix) bool { return p.Contains(ip) }
	return slices.ContainsFunc(blockedNets, in) || slices.ContainsFunc(a.Cfg.BlockedNetworks, in)
}

// SafeClient is for URLs that people supply: webhooks, slash commands, link previews. The check runs on the resolved
// address at dial time, so neither DNS rebinding nor a redirect can reach an internal service. In-cluster targets need
// their host listed in MUSTER_ALLOWED_INTERNAL_HOSTS (exact host, or .suffix).
func (a *App) SafeClient(timeout time.Duration) *http.Client {
	allowed := func(host string) bool {
		return slices.ContainsFunc(a.Cfg.AllowedInternalHosts, func(h string) bool {
			return strings.EqualFold(h, host) || (strings.HasPrefix(h, ".") && strings.HasSuffix(strings.ToLower(host), strings.ToLower(h)))
		})
	}
	t := &http.Transport{TLSHandshakeTimeout: 5 * time.Second, MaxIdleConns: 20, IdleConnTimeout: 30 * time.Second, ForceAttemptHTTP2: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			d := net.Dialer{Timeout: 5 * time.Second}
			if !allowed(host) {
				d.Control = func(_, address string, _ syscall.RawConn) error {
					ap, err := netip.ParseAddrPort(address)
					if err != nil {
						return err
					}
					if a.internalAddress(ap.Addr()) {
						a.Log.Warn("refused to call an internal address", "host", host, "address", address)
						return ErrInternalAddress
					}
					return nil
				}
			}
			return d.DialContext(ctx, network, addr)
		}}
	return &http.Client{Timeout: timeout, Transport: t, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if r.URL.Scheme != "https" && r.URL.Scheme != "http" {
			return errors.New("only http and https are allowed")
		}
		return nil
	}}
}

// TrustedClient is for endpoints an operator configured (Keycloak, Jira, S3, AI). caFile adds a private CA to the system roots.
func TrustedClient(caFile string, timeout time.Duration) (*http.Client, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost = 16
	if caFile != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s holds no usable certificates", caFile)
		}
		t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Timeout: timeout, Transport: t}, nil
}
