package api

import (
	"bytes"
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

// Compressed: text answers over 1 KB (the UI is often used over slow phone links).
var gzipTypes = map[string]bool{"application/json": true, "text/html": true, "text/css": true,
	"text/javascript": true, "application/javascript": true, "image/svg+xml": true}

const gzipMin = 1024

// gzipped compresses 200 answers of the text types when the client accepts it.
// Media, events and pictures pass straight through, unbuffered.
func gzipped(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		g := &gzipWriter{ResponseWriter: w}
		next.ServeHTTP(g, r)
		g.finish()
	})
}

type gzipWriter struct {
	http.ResponseWriter
	decided, buffering bool
	status             int
	buf                bytes.Buffer
}

func (g *gzipWriter) WriteHeader(status int) {
	if g.decided {
		return
	}
	g.decided, g.status = true, status
	h := g.Header()
	mt, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	if status == http.StatusOK && gzipTypes[mt] && h.Get("Content-Encoding") == "" {
		g.buffering = true // decided at the end, once the size is known
		return
	}
	g.ResponseWriter.WriteHeader(status)
}

func (g *gzipWriter) Write(b []byte) (int, error) {
	if !g.decided {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(b))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.buffering {
		return g.buf.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

// Flush lets server-sent events through as they are written.
func (g *gzipWriter) Flush() {
	if f, ok := g.ResponseWriter.(http.Flusher); ok && !g.buffering {
		f.Flush()
	}
}

func (g *gzipWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

// ReadFrom keeps sendfile for media that isn't compressed.
func (g *gzipWriter) ReadFrom(src io.Reader) (int64, error) {
	if !g.decided {
		g.WriteHeader(http.StatusOK)
	}
	if rf, ok := g.ResponseWriter.(io.ReaderFrom); ok && !g.buffering {
		return rf.ReadFrom(src)
	}
	return io.Copy(struct{ io.Writer }{g}, src)
}

func (g *gzipWriter) finish() {
	if !g.buffering {
		return
	}
	h := g.Header()
	body := g.buf.Bytes()
	if len(body) >= gzipMin {
		var z bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&z, 6)
		zw.Write(body)
		zw.Close()
		body = z.Bytes()
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	g.ResponseWriter.WriteHeader(g.status)
	g.ResponseWriter.Write(body)
}
