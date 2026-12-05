package api

import (
	"encoding/json"
	"io"
	"net/http"

	"tubegrab/internal/cookies"
)

const maxCookies = 1 << 20 // a browser's whole cookie jar is a few hundred KB

// GET /api/settings: what is set (the cookies only as counts, never their values).
func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"cookies": cookies.Read(s.P.Cookies)})
}

// POST /api/settings/cookies {"text": a cookies.txt or a JSON cookie export}.
func (s *Server) cookiesSave(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCookies))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "That's too big for a cookie export.")
		return
	}
	var data struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &data) != nil {
		writeError(w, http.StatusBadRequest, "Paste the cookies first.")
		return
	}
	st, err := cookies.Save(s.P.Cookies, data.Text)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	logf("YouTube cookies saved (%d)", st.YouTube)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"cookies": st})
}

// DELETE /api/settings/cookies
func (s *Server) cookiesRemove(w http.ResponseWriter, r *http.Request) {
	if err := cookies.Remove(s.P.Cookies); err != nil {
		serverError(w, err)
		return
	}
	logf("YouTube cookies removed")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"cookies": cookies.Read(s.P.Cookies)})
}
