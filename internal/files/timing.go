package files

import (
	"fmt"
	"io"
	"time"

	"idaten/internal/core"
)

// timing says, in the Server-Timing header, where an upload's time went: a slow one is the network or the server, and
// the person looking at it cannot tell which.
type timing struct {
	start   time.Time
	receive time.Duration // waiting for bytes from the client
	store   time.Duration // writing them down: the temporary copy, the checksum, the blob and its row
	preview time.Duration // reading a picture's size and drawing a smaller one
}

func startTiming() *timing { return &timing{start: time.Now()} }

// body counts the time each read of the request spends waiting.
func (t *timing) body(r io.ReadCloser) io.ReadCloser { return &timedBody{r, t} }

type timedBody struct {
	io.ReadCloser
	t *timing
}

func (b *timedBody) Read(p []byte) (int, error) {
	from := time.Now()
	n, err := b.ReadCloser.Read(p)
	b.t.receive += time.Since(from)
	return n, err
}

// header adds Server-Timing, in milliseconds. total also covers what has no name of its own, such as the access check.
func (t *timing) header(c *core.Ctx) {
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	c.W.Header().Set("Server-Timing", fmt.Sprintf("receive;dur=%.1f, store;dur=%.1f, preview;dur=%.1f, total;dur=%.1f",
		ms(t.receive), ms(t.store), ms(t.preview), ms(time.Since(t.start))))
}
