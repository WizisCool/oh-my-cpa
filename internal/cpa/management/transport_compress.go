package management

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
)

var (
	zstdDecoderPool = sync.Pool{
		New: func() any {
			dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
			if err != nil {
				return nil
			}
			return dec
		},
	}
	gzipReaderPool = sync.Pool{}
)

// compressingTransport negotiates zstd (preferred by CPA v8.1.36+) and gzip
// transparently on HTTP responses when the caller did not specify Accept-Encoding
// or Range headers. Pooled decoders keep per-request allocations near zero.
type compressingTransport struct {
	base *http.Transport
}

func newCompressingTransport(base *http.Transport) http.RoundTripper {
	// Disable net/http's built-in gzip-only negotiation so our wrapper negotiates
	// "zstd, gzip" cleanly and transparently decompresses both encodings.
	base.DisableCompression = true
	return &compressingTransport{base: base}
}

func (t *compressingTransport) unwrapTransport() *http.Transport {
	if t == nil {
		return nil
	}
	return t.base
}

func (t *compressingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	injected := false
	outReq := req
	if req.Method != http.MethodHead &&
		req.Header.Get("Accept-Encoding") == "" &&
		req.Header.Get("Range") == "" &&
		!strings.EqualFold(strings.TrimSpace(req.Header.Get("Upgrade")), "websocket") {
		outReq = req.Clone(req.Context())
		outReq.Header.Set("Accept-Encoding", "zstd, gzip")
		injected = true
	}

	resp, err := t.base.RoundTrip(outReq)
	if err != nil || !injected || resp == nil || resp.Body == nil || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		return resp, err
	}

	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch encoding {
	case "zstd":
		dec, _ := zstdDecoderPool.Get().(*zstd.Decoder)
		if dec == nil {
			var decErr error
			dec, decErr = zstd.NewReader(resp.Body, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
			if decErr != nil {
				_ = resp.Body.Close()
				return nil, decErr
			}
		} else if resetErr := dec.Reset(resp.Body); resetErr != nil {
			zstdDecoderPool.Put(dec)
			_ = resp.Body.Close()
			return nil, resetErr
		}
		resp.Body = &pooledZstdReadCloser{dec: dec, raw: resp.Body}
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Uncompressed = true

	case "gzip":
		var gr *gzip.Reader
		if pooled, ok := gzipReaderPool.Get().(*gzip.Reader); ok && pooled != nil {
			if resetErr := pooled.Reset(resp.Body); resetErr == nil {
				gr = pooled
			}
		}
		if gr == nil {
			var gzErr error
			gr, gzErr = gzip.NewReader(resp.Body)
			if gzErr != nil {
				_ = resp.Body.Close()
				return nil, gzErr
			}
		}
		resp.Body = &pooledGzipReadCloser{gr: gr, raw: resp.Body}
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Uncompressed = true
	}

	return resp, nil
}

type pooledZstdReadCloser struct {
	dec    *zstd.Decoder
	raw    io.ReadCloser
	closed bool
}

func (r *pooledZstdReadCloser) Read(p []byte) (int, error) {
	return r.dec.Read(p)
}

func (r *pooledZstdReadCloser) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	// Detach underlying reader before returning decoder to the pool.
	_ = r.dec.Reset(nil)
	zstdDecoderPool.Put(r.dec)
	r.dec = nil
	return r.raw.Close()
}

type pooledGzipReadCloser struct {
	gr     *gzip.Reader
	raw    io.ReadCloser
	closed bool
}

func (r *pooledGzipReadCloser) Read(p []byte) (int, error) {
	return r.gr.Read(p)
}

func (r *pooledGzipReadCloser) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	closeErr := r.gr.Close()
	gzipReaderPool.Put(r.gr)
	r.gr = nil
	rawErr := r.raw.Close()
	if closeErr != nil {
		return closeErr
	}
	return rawErr
}
