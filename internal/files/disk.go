package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// disk keeps blobs under one directory. With several pods the directory must be a shared (ReadWriteMany) volume.
type disk struct{ root string }

func newDisk(root string) (*disk, error) {
	if root == "" {
		return nil, errors.New("IDATEN_STORAGE_PATH: set the directory that holds uploaded files")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("IDATEN_STORAGE_PATH: %w", err)
	}
	return &disk{abs}, nil
}

func (d *disk) path(key string) (string, error) {
	if !fs.ValidPath(key) || key == "." {
		return "", fmt.Errorf("invalid blob key %q", key)
	}
	return filepath.Join(d.root, filepath.FromSlash(key)), nil
}

// part marks a file that is still being written. Its name follows from the key, so Delete finds what a crash left.
const part = ".part"

func (d *disk) Put(_ context.Context, key string, r io.Reader, size int64, _ string) error {
	p, err := d.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(p+part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails harmlessly after the rename
	defer f.Close()
	n, err := io.Copy(f, r)
	if err != nil {
		return err
	}
	if size >= 0 && n != size {
		return fmt.Errorf("blob %s: wrote %d bytes, expected %d", key, n, size)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

type section struct {
	io.Reader
	io.Closer
}

func (d *disk) Get(_ context.Context, key, rangeHeader string) (io.ReadCloser, http.Header, int, error) {
	p, err := d.path(key)
	if err != nil {
		return nil, nil, 0, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, 0, err
	}
	size := st.Size()
	h := http.Header{"Accept-Ranges": {"bytes"}}
	start, length, status := parseRange(rangeHeader, size)
	switch status {
	case 416:
		f.Close()
		h.Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
		h.Set("Content-Length", "0")
		return io.NopCloser(strings.NewReader("")), h, 416, nil
	case 206:
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, size))
	}
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	return section{io.NewSectionReader(f, start, length), f}, h, status, nil
}

// parseRange handles one byte range. Anything else (none, several, malformed) is answered with the whole file.
func parseRange(h string, size int64) (start, length int64, status int) {
	spec, ok := strings.CutPrefix(h, "bytes=")
	if !ok || strings.Contains(spec, ",") {
		return 0, size, 200
	}
	a, b, ok := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok {
		return 0, size, 200
	}
	if a == "" { // suffix: the last n bytes
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n < 0 {
			return 0, size, 200
		}
		if n == 0 || size == 0 {
			return 0, 0, 416
		}
		n = min(n, size)
		return size - n, n, 206
	}
	s, err := strconv.ParseInt(a, 10, 64)
	if err != nil || s < 0 {
		return 0, size, 200
	}
	e := size - 1
	if b != "" {
		v, err := strconv.ParseInt(b, 10, 64)
		if err != nil || v < s {
			return 0, size, 200
		}
		e = min(v, size-1)
	}
	if s >= size {
		return 0, 0, 416
	}
	return s, e - s + 1, 206
}

func (d *disk) Delete(_ context.Context, key string) error {
	p, err := d.path(key)
	if err != nil {
		return err
	}
	for _, name := range []string{p, p + part} {
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (d *disk) Check(context.Context) error {
	f, err := os.CreateTemp(d.root, ".check-*")
	if err != nil {
		return fmt.Errorf("storage directory is not writable: %w", err)
	}
	f.Close()
	return os.Remove(f.Name())
}
