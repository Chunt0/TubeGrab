// Package cookies: the browser cookies yt-dlp sends to YouTube (Settings →
// YouTube cookies). They are kept as a Netscape cookies.txt that only the
// server's user can read; the API says how many there are, never what they are.
package cookies

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Cookie is one line of a Netscape cookies.txt.
type Cookie struct {
	Domain   string
	Path     string
	Secure   bool
	HTTPOnly bool
	Expires  int64 // Unix seconds; 0: a session cookie
	Name     string
	Value    string
}

// Status: what the API shows of the saved cookies.
type Status struct {
	Set     bool `json:"set"`
	Count   int  `json:"count"`
	YouTube int  `json:"youtube"`
	Expired int  `json:"expired"` // YouTube cookies past their expiry
}

func isYouTube(domain string) bool {
	d := strings.TrimPrefix(strings.ToLower(domain), ".")
	return d == "youtube.com" || strings.HasSuffix(d, ".youtube.com")
}

// Parse reads a Netscape cookies.txt (as "Get cookies.txt LOCALLY" exports
// it) or a JSON list of cookies (as Cookie-Editor and EditThisCookie export).
func Parse(text string) ([]Cookie, error) {
	t := strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
	if t == "" {
		return nil, errors.New("Paste the cookies first.")
	}
	if strings.HasPrefix(t, "[") || strings.HasPrefix(t, "{") {
		return parseJSON(t)
	}
	var out []Cookie
	sc := bufio.NewScanner(strings.NewReader(t))
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), "\r")
		httpOnly := false
		if rest, ok := strings.CutPrefix(line, "#HttpOnly_"); ok {
			line, httpOnly = rest, true
		}
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) == 6 { // (an empty value loses its tab in some exports)
			f = append(f, "")
		}
		if len(f) != 7 {
			return nil, fmt.Errorf("Line %d isn't a cookie (a cookies.txt line has 7 tab-separated fields).", n)
		}
		exp, err := strconv.ParseFloat(strings.TrimSpace(f[4]), 64)
		if err != nil {
			return nil, fmt.Errorf("Line %d has no expiry time.", n)
		}
		out = append(out, Cookie{Domain: f[0], Path: f[2], Secure: strings.EqualFold(f[3], "TRUE"), HTTPOnly: httpOnly,
			Expires: int64(math.Max(0, exp)), Name: f[5], Value: f[6]})
	}
	if len(out) == 0 {
		return nil, errors.New("There are no cookies in it.")
	}
	return out, nil
}

func parseJSON(t string) ([]Cookie, error) {
	var list []map[string]any
	if strings.HasPrefix(t, "{") { // {"cookies": [...]}
		var wrapped map[string]json.RawMessage
		if json.Unmarshal([]byte(t), &wrapped) != nil || wrapped["cookies"] == nil {
			return nil, errors.New("That isn't a cookie export.")
		}
		t = string(wrapped["cookies"])
	}
	if err := json.Unmarshal([]byte(t), &list); err != nil {
		return nil, errors.New("That isn't a cookie export.")
	}
	var out []Cookie
	for _, c := range list {
		str := func(k string) string { s, _ := c[k].(string); return s }
		b := func(k string) bool { v, _ := c[k].(bool); return v }
		if str("name") == "" || str("domain") == "" {
			continue
		}
		domain := str("domain")
		if hostOnly, ok := c["hostOnly"].(bool); ok && !hostOnly && !strings.HasPrefix(domain, ".") {
			domain = "." + domain
		}
		var exp int64
		for _, k := range []string{"expirationDate", "expires", "expiry"} {
			if f, ok := c[k].(float64); ok && f > 0 {
				exp = int64(f)
				break
			}
		}
		path := str("path")
		if path == "" {
			path = "/"
		}
		out = append(out, Cookie{Domain: domain, Path: path, Secure: b("secure"), HTTPOnly: b("httpOnly"), Expires: exp,
			Name: str("name"), Value: str("value")})
	}
	if len(out) == 0 {
		return nil, errors.New("There are no cookies in it.")
	}
	return out, nil
}

// Netscape: the cookies as a cookies.txt.
func Netscape(cs []Cookie) string {
	var b strings.Builder
	b.WriteString("# Netscape HTTP Cookie File\n")
	tf := func(v bool) string {
		if v {
			return "TRUE"
		}
		return "FALSE"
	}
	for _, c := range cs {
		if c.HTTPOnly {
			b.WriteString("#HttpOnly_")
		}
		clean := func(s string) string { return strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s) }
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", clean(c.Domain), tf(strings.HasPrefix(c.Domain, ".")), clean(c.Path),
			tf(c.Secure), c.Expires, clean(c.Name), clean(c.Value))
	}
	return b.String()
}

func statusOf(cs []Cookie) Status {
	st := Status{Set: true, Count: len(cs)}
	now := time.Now().Unix()
	for _, c := range cs {
		if isYouTube(c.Domain) {
			st.YouTube++
			if c.Expires > 0 && c.Expires < now {
				st.Expired++
			}
		}
	}
	return st
}

// Read: the saved cookies' status.
func Read(path string) Status {
	b, err := os.ReadFile(path)
	if err != nil {
		return Status{}
	}
	cs, err := Parse(string(b))
	if err != nil {
		return Status{Set: true}
	}
	return statusOf(cs)
}

// Save checks the cookies and saves them for yt-dlp (readable only by the
// server's user). Cookies without any for YouTube are refused.
func Save(path, text string) (Status, error) {
	cs, err := Parse(text)
	if err != nil {
		return Status{}, err
	}
	st := statusOf(cs)
	if st.YouTube == 0 {
		return Status{}, errors.New("There are no YouTube cookies in it. Export them while on youtube.com, signed in.")
	}
	return st, WriteFile(path, []byte(Netscape(cs)))
}

// WriteFile replaces the cookies file at once, readable only by its owner.
func WriteFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cookies-*") // (0600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Remove forgets the saved cookies.
func Remove(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
