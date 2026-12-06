package pipe

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const bufferSize = 32 * 1024

var bufPool = sync.Pool{New: func() any {
	b := make([]byte, bufferSize)
	return &b
}}

type closeWriter interface {
	CloseWrite() error
}

// CloseWrite half-closes c when supported; yamux streams treat Close as a FIN.
func CloseWrite(c net.Conn) {
	if cw, ok := c.(closeWriter); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

// Pipe copies bytes in both directions between a (visitor side) and b (target side)
// until both directions reach EOF, honoring half-close semantics. bytesIn counts
// bytes copied from a to b, bytesOut counts bytes copied from b to a.
func Pipe(a, b net.Conn, bytesIn, bytesOut *atomic.Uint64) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := copyCount(b, a, bytesIn)
		if err != nil {
			abort(a, b)
			return
		}
		CloseWrite(b)
	}()
	_, err := copyCount(a, b, bytesOut)
	if err != nil {
		abort(a, b)
	} else {
		CloseWrite(a)
	}
	wg.Wait()
	_ = a.Close()
	_ = b.Close()
}

type countingWriter struct {
	w io.Writer
	n *atomic.Uint64
}

func (c countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 {
		c.n.Add(uint64(n))
	}
	return n, err
}

// copyCount hides ReaderFrom/WriterTo so io.CopyBuffer actually uses the pooled buffer.
func copyCount(dst io.Writer, src io.Reader, n *atomic.Uint64) (int64, error) {
	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)
	return io.CopyBuffer(struct{ io.Writer }{countingWriter{w: dst, n: n}}, struct{ io.Reader }{src}, *bp)
}

func abort(conns ...net.Conn) {
	for _, c := range conns {
		_ = c.SetDeadline(time.Now())
	}
}
