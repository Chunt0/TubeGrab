package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"encoding/hex"
	"log"
	"net/http"
	"strings"
)

func logf(format string, args ...any) { log.Printf(format, args...) }

// cachedJSON answers with JSON and an ETag (the body's hash unless given):
// when the client already has it, 304 and no body. gz: the body pre-compressed.
func cachedJSON(w http.ResponseWriter, r *http.Request, body []byte, etag string, gz []byte) {
	if etag == "" {
		h := sha1.Sum(body)
		etag = hex.EncodeToString(h[:])[:20]
	}
	h := w.Header()
	h.Set("ETag", `"`+etag+`"`)
	h.Set("Cache-Control", "no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json")
	h.Add("Vary", "Accept-Encoding")
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && len(body) > 1024 {
		if gz == nil {
			gz = gzipBytes(body)
		}
		h.Set("Content-Encoding", "gzip")
		body = gz
	}
	w.WriteHeader(http.StatusOK)
	w.Write(body)
}

// etagMatches: is etag among the strong tags of an If-None-Match header (or "*")?
func etagMatches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimSpace(t)
		if t == "*" {
			return true
		}
		if !strings.HasPrefix(t, "W/") && strings.Trim(t, `"`) == etag {
			return true
		}
	}
	return false
}

func gzipBytes(b []byte) []byte {
	var z bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&z, 5)
	zw.Write(b)
	zw.Close()
	return z.Bytes()
}
