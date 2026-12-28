package notify

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var b64 = base64.RawURLEncoding

// decodeKey accepts the URL-safe and standard alphabets, padded or not, as browsers differ.
func decodeKey(s string) ([]byte, error) {
	return b64.DecodeString(strings.NewReplacer("+", "-", "/", "_", "=", "").Replace(s))
}

// encrypt builds an RFC 8291 aes128gcm body for one subscription. sender and salt must be fresh for every message.
func encrypt(plain, uaPublic, authSecret []byte, sender *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	ua, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, err
	}
	shared, err := sender.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asPublic := sender.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, authSecret, "WebPush: info\x00"+string(uaPublic)+string(asPublic), 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	// The nonce comes from HKDF over a fresh salt and key pair, as the RFC requires, so it cannot repeat.
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := append([]byte{}, salt...)
	out = binary.BigEndian.AppendUint32(out, 4096)
	out = append(out, byte(len(asPublic)))
	out = append(out, asPublic...)
	return aead.Seal(out, nonce, append(bytes.Clone(plain), 2), nil), nil // 2 marks the last record
}

type vapidKey struct {
	private *ecdsa.PrivateKey
	public  string
	subject string
}

func loadVAPID(private, subject string) (*vapidKey, error) {
	raw, err := decodeKey(private)
	if err != nil {
		return nil, errors.New("MUSTER_VAPID_PRIVATE_KEY is not base64")
	}
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, fmt.Errorf("MUSTER_VAPID_PRIVATE_KEY is not a P-256 key: %w", err)
	}
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &vapidKey{k, b64.EncodeToString(pub), subject}, nil
}

// authorization is the RFC 8292 header: an ES256 token naming the push service it is for.
func (v *vapidKey) authorization(endpoint string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	claims, _ := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": now.Add(12 * time.Hour).Unix(), "sub": v.subject})
	signing := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	h := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, v.private, h[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signing + "." + b64.EncodeToString(sig) + ", k=" + v.public, nil
}

type subscription struct {
	endpoint, p256dh, auth string
}

var errGone = errors.New("subscription is gone")

type permanent struct{ error }

// push sends one payload to one browser. errGone means drop the subscription; permanent means do not retry.
func (s *service) push(ctx context.Context, sub subscription, payload []byte, urgent bool) error {
	if !strings.HasPrefix(sub.endpoint, "https://") {
		return permanent{errors.New("the push address is not https")}
	}
	ua, err1 := decodeKey(sub.p256dh)
	auth, err2 := decodeKey(sub.auth)
	if err := errors.Join(err1, err2); err != nil {
		return errGone
	}
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	body, err := encrypt(payload, ua, auth, sender, salt)
	if err != nil {
		return permanent{err}
	}
	authz, err := s.vapid.authorization(sub.endpoint, time.Now())
	if err != nil {
		return permanent{err}
	}
	req, err := http.NewRequestWithContext(ctx, "POST", sub.endpoint, bytes.NewReader(body))
	if err != nil {
		return permanent{err}
	}
	req.Header.Set("Authorization", authz)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "86400")
	req.Header.Set("Urgency", map[bool]string{true: "high", false: "normal"}[urgent])
	res, err := s.client.Do(req)
	if err != nil {
		return errors.New("the push service could not be reached")
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	case res.StatusCode == 404 || res.StatusCode == 410:
		return errGone
	case res.StatusCode == 429 || res.StatusCode >= 500:
		return fmt.Errorf("the push service answered %d", res.StatusCode)
	}
	return permanent{fmt.Errorf("the push service refused it (%d)", res.StatusCode)}
}

// PrintKeys writes a new VAPID key pair as environment settings, for `muster vapid`.
func PrintKeys() error {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(os.Stdout, "MUSTER_VAPID_PRIVATE_KEY=%s\nMUSTER_VAPID_PUBLIC_KEY=%s\n", b64.EncodeToString(k.Bytes()), b64.EncodeToString(k.PublicKey().Bytes()))
	return err
}
