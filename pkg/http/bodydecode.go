package http

import (
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"slices"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/log"
)

const bodyDecodeName = "http:body-decode"

const decodedBodyContextKey = "http:decoded-body"

func bodyDecode(encodings []string, maxDecodedBodyBytes int64, localizer i18n.Localizer) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body == nil {
			c.Next()
			return
		}
		codings := contentEncodings(c.Request.Header.Values("Content-Encoding"))
		if len(codings) == 0 {
			c.Next()
			return
		}
		if len(codings) != 1 || !slices.Contains(encodings, codings[0]) {
			c.Header("Accept-Encoding", strings.Join(encodings, ", "))
			Fail(c, Problem{
				Status: nethttp.StatusUnsupportedMediaType,
				Title:  refusalTitle(c.Request.Context(), localizer, nethttp.StatusUnsupportedMediaType),
			})
			return
		}

		original := c.Request.Body
		decoder, err := newBodyDecoder(codings[0], original)
		if err != nil {
			var tooLarge *nethttp.MaxBytesError
			if errors.As(err, &tooLarge) {
				Fail(c, Problem{
					Status: nethttp.StatusRequestEntityTooLarge,
					Title:  refusalTitle(c.Request.Context(), localizer, nethttp.StatusRequestEntityTooLarge),
					Cause:  tooLarge,
				})
				return
			}
			_ = c.Error(err)
			Fail(c, Problem{
				Status: nethttp.StatusBadRequest,
				Title:  refusalTitle(c.Request.Context(), localizer, nethttp.StatusBadRequest),
				Cause:  err,
			})
			return
		}

		var writer *bodyLimitWriter
		if limited, ok := c.Writer.(*bodyLimitWriter); ok {
			writer = limited
		}
		c.Request.Body = &decodedBody{
			ReadCloser: nethttp.MaxBytesReader(c.Writer, decoderBelowReader{ReadCloser: decoder}, maxDecodedBodyBytes),
			c:          c,
			limit:      maxDecodedBodyBytes,
			writer:     writer,
			decoder:    decoder,
			original:   original,
		}
		c.Set(decodedBodyContextKey, true)
		c.Request.Header.Del("Content-Encoding")
		c.Request.Header.Del("Content-Length")
		c.Request.ContentLength = -1
		c.Next()
	}
}

func contentEncodings(lines []string) []string {
	var codings []string
	for _, line := range lines {
		for _, token := range strings.Split(line, ",") {
			token = strings.ToLower(strings.TrimSpace(token))
			switch token {
			case "", "identity":
				continue
			case "x-gzip":
				token = "gzip"
			}
			codings = append(codings, token)
		}
	}
	return codings
}

func newBodyDecoder(coding string, body io.Reader) (io.ReadCloser, error) {
	switch coding {
	case "gzip":
		return gzip.NewReader(body)
	case "deflate":
		return zlib.NewReader(body)
	default:
		return nil, fmt.Errorf("http: unsupported content coding %q", coding)
	}
}

type decodedBody struct {
	io.ReadCloser
	c        *gin.Context
	limit    int64
	once     sync.Once
	writer   *bodyLimitWriter
	decoder  io.Closer
	original io.Closer
}

// decoderBelowError marks a limit error that came through the decoder from the raw
// body limit, so decodedBody records only errors its own MaxBytesReader raises.
type decoderBelowError struct{ err error }

func (e decoderBelowError) Error() string { return e.err.Error() }
func (e decoderBelowError) Unwrap() error { return e.err }

type decoderBelowReader struct{ io.ReadCloser }

func (r decoderBelowReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	var tooLarge *nethttp.MaxBytesError
	if err != nil && errors.As(err, &tooLarge) {
		return n, decoderBelowError{err: err}
	}
	return n, err
}

func (b *decodedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	var tooLarge *nethttp.MaxBytesError
	var below decoderBelowError
	if errors.As(err, &tooLarge) && !errors.As(err, &below) {
		b.once.Do(func() {
			_ = b.c.Error(err)
			log.FromContext(b.c.Request.Context()).Warn(
				"a decoded request body reached the endpoint's decoded limit while being read",
				"limit", b.limit,
			)
			if b.writer != nil {
				b.writer.cross(tooLarge)
			}
		})
	}
	return n, err
}

func (b *decodedBody) Close() error {
	return errors.Join(b.decoder.Close(), b.original.Close())
}
