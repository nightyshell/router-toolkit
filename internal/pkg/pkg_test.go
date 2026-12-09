package pkg

import "testing"

func TestParseList(t *testing.T) {
	out := "curl - 8.5.0-1 - A client-side URL transfer utility\nlibcurl - 8.5.0-1\nUpdating list...\nmc - 4.8 - file manager - with dash\n"
	l := ParseList(out)
	if len(l) != 3 || l[0].Name != "curl" || l[1].Version != "8.5.0-1" || l[2].Desc != "file manager - with dash" {
		t.Fatalf("%+v", l)
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"curl", "libc++", "python3-pip", "a.b_c"} {
		if !ValidName(ok) {
			t.Errorf("%q", ok)
		}
	}
	for _, bad := range []string{"", "-rf", "a b", "a;b", "$(x)", "*", "a/b"} {
		if ValidName(bad) {
			t.Errorf("%q", bad)
		}
	}
}
