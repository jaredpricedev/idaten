package files

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"idaten/internal/config"
	"idaten/internal/core"
)

// s3 talks to any S3-compatible store (Ceph RGW, MinIO, AWS) with SigV4 over net/http.
type s3 struct {
	base                           *url.URL // endpoint, with the bucket in the host for virtual-host style
	bucket, prefix, region, ak, sk string
	pathStyle                      bool
	cl                             *http.Client
}

const unsigned = "UNSIGNED-PAYLOAD"

func newS3(c config.Storage) (*s3, error) {
	u, err := url.Parse(strings.TrimRight(c.Endpoint, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("IDATEN_S3_ENDPOINT: want a URL such as https://s3.example.mil, got %q", c.Endpoint)
	}
	if c.Bucket == "" || c.AccessKey == "" || c.SecretKey == "" {
		return nil, errors.New("IDATEN_S3_BUCKET, IDATEN_S3_ACCESS_KEY and IDATEN_S3_SECRET_KEY are all required")
	}
	cl, err := core.TrustedClient(c.CAFile, 0) // no overall timeout: a large download may take minutes; the request context bounds it
	if err != nil {
		return nil, fmt.Errorf("IDATEN_S3_CA_FILE: %w", err)
	}
	if t, ok := cl.Transport.(*http.Transport); ok {
		t.ResponseHeaderTimeout = 2 * time.Minute
		t.DisableCompression = true
	}
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s := &s3{base: u, bucket: c.Bucket, region: c.Region, ak: c.AccessKey, sk: c.SecretKey, pathStyle: c.PathStyle, cl: cl}
	if s.region == "" {
		s.region = "us-east-1"
	}
	if p := strings.Trim(c.Prefix, "/"); p != "" {
		s.prefix = p + "/"
	}
	if !s.pathStyle {
		u.Host = c.Bucket + "." + u.Host
	}
	return s, nil
}

// request builds an unsigned request for an object key; an empty key addresses the bucket.
func (s *s3) request(ctx context.Context, method, key string, body io.Reader) (*http.Request, error) {
	p := s.base.Path
	if s.pathStyle {
		p += "/" + s.bucket
	}
	if key != "" {
		p += "/" + s.prefix + key
	}
	if p == "" {
		p = "/"
	}
	u := *s.base
	u.Path, u.RawPath = p, uriEncode(p, true)
	return http.NewRequestWithContext(ctx, method, u.String(), body)
}

func (s *s3) do(req *http.Request, payload string) (*http.Response, error) {
	signV4(req, payload, time.Now(), s.region, "s3", s.ak, s.sk)
	res, err := s.cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("object storage: %w", err)
	}
	return res, nil
}

func s3Error(res *http.Response) error {
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
	if res.StatusCode == 404 && !strings.Contains(string(b), "NoSuchBucket") {
		return fs.ErrNotExist
	}
	return fmt.Errorf("object storage answered %s: %s", res.Status, strings.TrimSpace(string(b)))
}

func (s *s3) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	payload := unsigned
	// Without TLS nothing else protects the body, so sign its hash. That means reading it twice.
	if s.base.Scheme != "https" || size < 0 {
		rs, ok := r.(io.ReadSeeker)
		if !ok {
			f, err := os.CreateTemp("", "idaten-s3-*")
			if err != nil {
				return err
			}
			defer func() { f.Close(); os.Remove(f.Name()) }()
			if _, err := io.Copy(f, r); err != nil {
				return err
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return err
			}
			rs = f
		}
		at, err := rs.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, rs)
		if err != nil {
			return err
		}
		if _, err := rs.Seek(at, io.SeekStart); err != nil {
			return err
		}
		if size >= 0 && n != size {
			return fmt.Errorf("blob %s: read %d bytes, expected %d", key, n, size)
		}
		size, payload, r = n, hex.EncodeToString(h.Sum(nil)), rs
	}
	var body io.Reader = io.NopCloser(r) // the caller keeps ownership of r
	if size == 0 {
		body = http.NoBody
	}
	req, err := s.request(ctx, "PUT", key, body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	res, err := s.do(req, payload)
	if err != nil {
		return err
	}
	if res.StatusCode != 200 {
		return s3Error(res)
	}
	return res.Body.Close()
}

var emptyHash = hex.EncodeToString(sha256.New().Sum(nil))

func (s *s3) Get(ctx context.Context, key, rangeHeader string) (io.ReadCloser, http.Header, int, error) {
	req, err := s.request(ctx, "GET", key, nil)
	if err != nil {
		return nil, nil, 0, err
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	res, err := s.do(req, emptyHash)
	if err != nil {
		return nil, nil, 0, err
	}
	h := http.Header{}
	for _, k := range []string{"Accept-Ranges", "Content-Length", "Content-Range"} {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	switch res.StatusCode {
	case 200, 206:
		return res.Body, h, res.StatusCode, nil
	case 416: // the store's XML explanation is not part of the file
		res.Body.Close()
		h.Set("Content-Length", "0")
		return http.NoBody, h, 416, nil
	}
	return nil, nil, 0, s3Error(res)
}

func (s *s3) Delete(ctx context.Context, key string) error {
	req, err := s.request(ctx, "DELETE", key, nil)
	if err != nil {
		return err
	}
	res, err := s.do(req, emptyHash)
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		if err := s3Error(res); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return res.Body.Close()
}

// Check asks for the bucket itself, which proves the endpoint, TLS trust, credentials and bucket name.
func (s *s3) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := s.request(ctx, "HEAD", "", nil)
	if err != nil {
		return err
	}
	res, err := s.do(req, emptyHash)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("object storage answered %s for bucket %q; check the endpoint, bucket name and access keys", res.Status, s.bucket)
	}
	return nil
}

// ───────── AWS Signature Version 4

// uriEncode is AWS's encoding: everything but unreserved characters, keeping "/" in paths.
func uriEncode(s string, keepSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' || (c == '/' && keepSlash) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func hmacSHA(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// signV4 signs the host and every header already set on req. For service "s3" it also sends the payload hash header.
func signV4(req *http.Request, payload string, at time.Time, region, service, ak, sk string) {
	amzDate := at.UTC().Format("20060102T150405Z")
	day := amzDate[:8]
	req.Header.Set("X-Amz-Date", amzDate)
	if service == "s3" {
		req.Header.Set("X-Amz-Content-Sha256", payload)
	}
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	headers := map[string]string{"host": host}
	for k, v := range req.Header {
		headers[strings.ToLower(k)] = strings.Join(strings.Fields(strings.Join(v, ",")), " ")
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	slices.Sort(names)
	var canon strings.Builder
	for _, k := range names {
		canon.WriteString(k + ":" + headers[k] + "\n")
	}
	signed := strings.Join(names, ";")
	var query []string
	for k, vs := range req.URL.Query() {
		for _, v := range vs {
			query = append(query, uriEncode(k, false)+"="+uriEncode(v, false))
		}
	}
	slices.Sort(query)
	path := uriEncode(req.URL.Path, true)
	if path == "" {
		path = "/"
	}
	creq := strings.Join([]string{req.Method, path, strings.Join(query, "&"), canon.String(), signed, payload}, "\n")
	sum := sha256.Sum256([]byte(creq))
	scope := day + "/" + region + "/" + service + "/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	key := hmacSHA(hmacSHA(hmacSHA(hmacSHA([]byte("AWS4"+sk), day), region), service), "aws4_request")
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+ak+"/"+scope+", SignedHeaders="+signed+", Signature="+hex.EncodeToString(hmacSHA(key, toSign)))
}
