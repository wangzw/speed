package http

import (
	"bufio"
	"net"
	nethttp "net/http"
	"sync"

	"github.com/gin-gonic/gin"
)

type bodyLimitWriter struct {
	gin.ResponseWriter
	mu         sync.Mutex
	suppressed bool
	crossing   *nethttp.MaxBytesError
}

var _ gin.ResponseWriter = (*bodyLimitWriter)(nil)

func (w *bodyLimitWriter) Unwrap() nethttp.ResponseWriter {
	return w.ResponseWriter
}

func (w *bodyLimitWriter) Header() nethttp.Header {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.suppressed {
		return w.ResponseWriter.Header()
	}
	return make(nethttp.Header)
}

func (w *bodyLimitWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.suppressed {
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *bodyLimitWriter) WriteHeaderNow() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.suppressed {
		return
	}
	w.ResponseWriter.WriteHeaderNow()
}

func (w *bodyLimitWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.suppressed {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

func (w *bodyLimitWriter) WriteString(s string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.suppressed {
		return len(s), nil
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *bodyLimitWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.suppressed {
		return
	}
	w.ResponseWriter.Flush()
}

func (w *bodyLimitWriter) Status() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.suppressed {
		return nethttp.StatusRequestEntityTooLarge
	}
	return w.ResponseWriter.Status()
}

func (w *bodyLimitWriter) Size() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.suppressed {
		return 0
	}
	return w.ResponseWriter.Size()
}

func (w *bodyLimitWriter) Written() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.suppressed {
		return true
	}
	return w.ResponseWriter.Written()
}

func (w *bodyLimitWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ResponseWriter.Hijack()
}

func (w *bodyLimitWriter) cross(err *nethttp.MaxBytesError) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.suppressed || w.ResponseWriter.Written() {
		return
	}
	w.suppressed = true
	w.crossing = err
}

func resetHeader(dst, src nethttp.Header) {
	clear(dst)
	for name, values := range src {
		dst[name] = values
	}
}

func (w *bodyLimitWriter) suppressedWithCause() (*nethttp.MaxBytesError, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.crossing, w.suppressed
}
