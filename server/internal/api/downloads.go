package api

import (
	"net/http"
	"strings"
)

// Download formats: video is always 720p (AV1/VP9 preferred); old clients and
// saved choices may still send a resolution.
var formats = map[string]bool{"video": true, "audio": true}
var formatAliases = map[string]string{"best": "video", "2160p": "video", "1080p": "video", "720p": "video", "480p": "video"}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	if s.Downloads == nil {
		writeError(w, http.StatusServiceUnavailable, "Downloads aren't available.")
		return
	}
	data := body(r)
	url, _ := data["url"].(string)
	url = strings.TrimSpace(url)
	format := "audio"
	if f := data["format"]; truthy(f) {
		format, _ = f.(string) // (anything but text is an unknown format)
	}
	if a, ok := formatAliases[format]; ok {
		format = a
	}
	playlist := true
	if v, has := data["playlist"]; has {
		playlist = truthy(v)
	}
	lower := strings.ToLower(url)
	switch {
	case url == "":
		writeError(w, http.StatusBadRequest, "A URL is required.")
	case !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://"):
		writeError(w, http.StatusBadRequest, "URL must start with http:// or https://")
	case !formats[format]:
		writeError(w, http.StatusBadRequest, "Unknown format.")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"job": s.Downloads.Add(url, format, playlist)})
	}
}

func (s *Server) jobsList(w http.ResponseWriter, r *http.Request) {
	list := []any{}
	if s.Downloads != nil {
		for _, j := range s.Downloads.List() {
			list = append(list, j)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}

func (s *Server) jobCancel(w http.ResponseWriter, r *http.Request) {
	if s.Downloads == nil || !s.Downloads.Cancel(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, "Unknown job.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
