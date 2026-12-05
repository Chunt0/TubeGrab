package cookies

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const netscape = "# Netscape HTTP Cookie File\r\n" +
	"# a comment\r\n" +
	".youtube.com\tTRUE\t/\tTRUE\t1893456000\tLOGIN_INFO\tabc\r\n" +
	"#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t1893456000\t__Secure-3PSID\txyz\r\n" +
	".youtube.com\tTRUE\t/\tFALSE\t1000\tOLD\tgone\r\n" +
	".google.com\tTRUE\t/\tTRUE\t0\tNID\t\r\n"

func TestParseNetscape(t *testing.T) {
	cs, err := Parse("\ufeff" + netscape)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 4 || !cs[1].HTTPOnly || cs[1].Name != "__Secure-3PSID" || cs[3].Value != "" || cs[0].Expires != 1893456000 {
		t.Errorf("%+v", cs)
	}
	st := statusOf(cs)
	if st != (Status{Set: true, Count: 4, YouTube: 3, Expired: 1}) {
		t.Errorf("%+v", st)
	}
	// written back, it reads the same
	again, err := Parse(Netscape(cs))
	if err != nil || len(again) != 4 || again[1] != cs[1] {
		t.Errorf("%v %+v", err, again)
	}
}

func TestParseJSONExports(t *testing.T) {
	editor := `[{"domain": "youtube.com", "hostOnly": false, "name": "SID", "value": "v", "path": "/", "secure": true,
	  "httpOnly": true, "expirationDate": 1893456000.5}, {"domain": "www.youtube.com", "hostOnly": true, "name": "PREF",
	  "value": "f6=8", "session": true}]`
	cs, err := Parse(editor)
	if err != nil {
		t.Fatal(err)
	}
	if cs[0].Domain != ".youtube.com" || cs[0].Expires != 1893456000 || !cs[0].HTTPOnly || cs[1].Domain != "www.youtube.com" ||
		cs[1].Path != "/" || cs[1].Expires != 0 {
		t.Errorf("%+v", cs)
	}
	if line := strings.Split(Netscape(cs), "\n")[1]; line != "#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t1893456000\tSID\tv" {
		t.Errorf("%q", line)
	}
	if _, err := Parse(`{"cookies": ` + editor + `}`); err != nil {
		t.Error(err)
	}
}

func TestBadInputIsRefused(t *testing.T) {
	for text, want := range map[string]string{
		"":                  "Paste the cookies first",
		"   \n":             "Paste the cookies first",
		"# only comments\n": "no cookies",
		"SID=abc; HSID=def": "Line 1 isn't a cookie",
		".youtube.com\tTRUE\t/\tTRUE\tsoon\tSID\tv": "no expiry",
		"[1, 2]":        "isn't a cookie export",
		"{\"nope\": 1}": "isn't a cookie export",
	} {
		if _, err := Parse(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
	path := filepath.Join(t.TempDir(), "cookies.txt")
	if _, err := Save(path, ".google.com\tTRUE\t/\tTRUE\t0\tNID\tx\n"); err == nil || !strings.Contains(err.Error(), "no YouTube cookies") {
		t.Errorf("saved cookies without YouTube's: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a refused export was written")
	}
}

func TestSavedCookiesAreForTheServerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.txt")
	st, err := Save(path, netscape)
	if err != nil || st.YouTube != 3 {
		t.Fatal(st, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info.Mode(), err)
	}
	if got := Read(path); got != st {
		t.Errorf("read back %+v, saved %+v", got, st)
	}
	if err := Remove(path); err != nil || Read(path).Set {
		t.Error("not removed")
	}
	if err := Remove(path); err != nil {
		t.Error("removing nothing is an error")
	}
}
