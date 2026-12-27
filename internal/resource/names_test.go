package resource

import (
	"testing"

	"github.com/universal-recovery-engine/ure/internal/crypto"
)

func TestNormalizeRelPathPerPlatform(t *testing.T) {
	for _, c := range []struct {
		in      string
		windows bool
		want    string // empty: refused
	}{
		{`a\b`, true, "a/b"},
		{`a\b`, false, `a\b`},
		{"a:b", true, ""},
		{"a:b", false, "a:b"},
		{"C:/x", false, ""},
		{"dir/NUL.txt", true, ""},
		{"dir/com1", true, ""},
		{"dir/nul", false, "dir/nul"},
		{"trailing.", true, ""},
		{"console.log", true, "console.log"},
	} {
		got, err := normalizeRelPath(c.in, c.windows)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%q windows=%t: got %q err=%v, want %q", c.in, c.windows, got, err, c.want)
		}
	}
	for id, ok := range map[string]bool{"app-data": true, "a.b": true, "..": false, ".": false, `..\x`: false, "a/b": false, "": false} {
		if ValidResourceID(id) != ok {
			t.Errorf("ValidResourceID(%q) != %t", id, ok)
		}
	}
}

func TestPgTypeNames(t *testing.T) {
	for typ, ok := range map[string]bool{
		"character varying(20)": true, "timestamp(3) with time zone": true, "integer[]": true, `public."My; Type"`: true, "numeric(3,-2)": true,
		"text); DROP TABLE x; --": false, `"open`: false, "": false, "text -- x": false,
	} {
		if validPgType(typ) != ok {
			t.Errorf("validPgType(%q) != %t", typ, ok)
		}
	}
}

func TestScrubKeepsNoPasswordPart(t *testing.T) {
	for in, want := range map[string]string{
		"postgres://u:p@ss@host/db":            "postgres://u:[REDACTED]@host/db",
		`password="two words" rest`:            "password=[REDACTED] rest",
		`host=h password='it\'s here' user=me`: "host=h password=[REDACTED] user=me",
	} {
		if got := crypto.ScrubString(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}
