package files

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"idaten/internal/config"
)

const (
	testAK = "AKIDEXAMPLE"
	testSK = "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"
)

// Published vectors: the get-vanilla case of the AWS SigV4 test suite, and the "GET object" example from the
// S3 signing documentation.
func TestSignV4PublishedVectors(t *testing.T) {
	check := func(req *http.Request, payload, at, service, ak, sk, want string) {
		t.Helper()
		when, _ := time.Parse("20060102T150405Z", at)
		signV4(req, payload, when, "us-east-1", service, ak, sk)
		if got := req.Header.Get("Authorization"); !strings.HasSuffix(got, "Signature="+want) {
			t.Errorf("signature: %s, want %s", got, want)
		}
	}
	r, _ := http.NewRequest("GET", "https://example.amazonaws.com/", nil)
	check(r, emptyHash, "20150830T123600Z", "service", testAK, testSK, "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31")
	r, _ = http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	r.Header.Set("Range", "bytes=0-9")
	check(r, emptyHash, "20130524T000000Z", "s3", "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41")
}

// fakeS3 is a tiny object store that checks signatures with its own reading of the SigV4 rules.
type fakeS3 struct {
	mu       sync.Mutex
	obj      map[string][]byte
	payloads []string
}

var authRe = regexp.MustCompile(`^AWS4-HMAC-SHA256 Credential=([^/]+)/(\d{8})/([^/]+)/s3/aws4_request, SignedHeaders=([a-z0-9;-]+), Signature=([0-9a-f]{64})$`)

func (f *fakeS3) verify(r *http.Request, body []byte) error {
	m := authRe.FindStringSubmatch(r.Header.Get("Authorization"))
	if m == nil || m[1] != testAK {
		return errors.New("bad authorization header")
	}
	var headers string
	names := strings.Split(m[4], ";")
	if !sort.StringsAreSorted(names) {
		return errors.New("signed headers not sorted")
	}
	for _, n := range names {
		v := r.Header.Get(n)
		if n == "host" {
			v = r.Host
		}
		if n == "content-length" {
			return errors.New("unexpected content-length")
		}
		headers += n + ":" + strings.TrimSpace(v) + "\n"
	}
	for _, must := range []string{"host", "x-amz-date", "x-amz-content-sha256"} {
		if !strings.Contains(";"+m[4]+";", ";"+must+";") {
			return errors.New(must + " not signed")
		}
	}
	payload := r.Header.Get("X-Amz-Content-Sha256")
	if payload != unsigned {
		sum := sha256.Sum256(body)
		if payload != hex.EncodeToString(sum[:]) {
			return errors.New("payload hash does not match body")
		}
	}
	// The path exactly as it came over the wire.
	path, _, _ := strings.Cut(r.RequestURI, "?")
	creq := r.Method + "\n" + path + "\n" + r.URL.RawQuery + "\n" + headers + "\n" + m[4] + "\n" + payload
	sum := sha256.Sum256([]byte(creq))
	key := []byte("AWS4" + testSK)
	for _, part := range []string{m[2], m[3], "s3", "aws4_request"} {
		h := hmac.New(sha256.New, key)
		io.WriteString(h, part)
		key = h.Sum(nil)
	}
	h := hmac.New(sha256.New, key)
	io.WriteString(h, "AWS4-HMAC-SHA256\n"+r.Header.Get("X-Amz-Date")+"\n"+m[2]+"/"+m[3]+"/s3/aws4_request\n"+hex.EncodeToString(sum[:]))
	if hex.EncodeToString(h.Sum(nil)) != m[5] {
		return errors.New("SignatureDoesNotMatch")
	}
	return nil
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if err := f.verify(r, body); err != nil {
		http.Error(w, err.Error(), 403)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key, err := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/bkt"))
	if err != nil || !strings.HasPrefix(r.URL.Path, "/bkt") {
		http.Error(w, "NoSuchBucket", 404)
		return
	}
	switch r.Method {
	case "PUT":
		f.obj[key] = body
		f.payloads = append(f.payloads, r.Header.Get("X-Amz-Content-Sha256"))
	case "GET":
		b, ok := f.obj[key]
		if !ok {
			http.Error(w, "<Error><Code>NoSuchKey</Code></Error>", 404)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
	case "DELETE":
		delete(f.obj, key)
		w.WriteHeader(204)
	case "HEAD":
	}
}

// onlyReader hides Seek, as a network body would.
type onlyReader struct{ r io.Reader }

func (o onlyReader) Read(p []byte) (int, error) { return o.r.Read(p) }

func TestS3(t *testing.T) {
	ctx := context.Background()
	for _, secure := range []bool{false, true} {
		fake := &fakeS3{obj: map[string][]byte{}}
		cfg := config.Storage{Driver: "s3", Bucket: "bkt", Region: "us-east-1", AccessKey: testAK, SecretKey: testSK, Prefix: "/pre fix/", PathStyle: true}
		var srv *httptest.Server
		if secure { // behind a private CA, as in an enclave
			srv = httptest.NewTLSServer(fake)
			cfg.CAFile = filepath.Join(t.TempDir(), "ca.pem")
			if err := os.WriteFile(cfg.CAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			srv = httptest.NewServer(fake)
		}
		defer srv.Close()
		cfg.Endpoint = srv.URL
		b, err := NewBlobs(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Check(ctx); err != nil {
			t.Fatal(err)
		}
		data := []byte("0123456789abcdef")
		key := "files/a+b (1)é.txt"
		if err := b.Put(ctx, key, onlyReader{bytes.NewReader(data)}, int64(len(data)), "text/plain"); err != nil {
			t.Fatal(err)
		}
		if got := fake.obj["/pre fix/"+key]; !bytes.Equal(got, data) {
			t.Fatalf("stored %q under %v", got, fake.obj)
		}
		if (fake.payloads[0] == unsigned) != secure {
			t.Errorf("secure=%v sent payload %s", secure, fake.payloads[0])
		}
		read := func(rng string) (string, int, http.Header) {
			body, h, status, err := b.Get(ctx, key, rng)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			got, _ := io.ReadAll(body)
			return string(got), status, h
		}
		if got, st, _ := read(""); st != 200 || got != string(data) {
			t.Errorf("get: %d %q", st, got)
		}
		if got, st, h := read("bytes=2-4"); st != 206 || got != "234" || h.Get("Content-Range") != "bytes 2-4/16" {
			t.Errorf("range: %d %q %v", st, got, h)
		}
		if got, st, _ := read("bytes=99-"); st != 416 || got != "" {
			t.Errorf("unsatisfiable range: %d %q", st, got)
		}
		if err := b.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := b.Get(ctx, key, ""); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("after delete: %v", err)
		}
		cfg.SecretKey = "wrong-secret-wrong-secret"
		bad, _ := NewBlobs(cfg)
		if err := bad.Check(ctx); err == nil {
			t.Error("Check accepted a wrong secret key")
		}
	}
}

func TestDisk(t *testing.T) {
	ctx := context.Background()
	b, err := NewBlobs(config.Storage{Driver: "disk", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Put(ctx, "../escape", strings.NewReader("x"), 1, ""); err == nil {
		t.Error("a key outside the root was accepted")
	}
	if err := b.Put(ctx, "a/b", strings.NewReader("0123456789"), 10, ""); err != nil {
		t.Fatal(err)
	}
	for rng, want := range map[string]string{"": "0123456789", "bytes=-3": "789", "bytes=8-100": "89", "bytes=0-0,2-3": "0123456789"} {
		body, _, _, err := b.Get(ctx, "a/b", rng)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(body)
		body.Close()
		if string(got) != want {
			t.Errorf("%q: got %q want %q", rng, got, want)
		}
	}
	if err := errors.Join(b.Delete(ctx, "a/b"), b.Delete(ctx, "a/b"), b.Check(ctx)); err != nil {
		t.Fatal(err)
	}
}
