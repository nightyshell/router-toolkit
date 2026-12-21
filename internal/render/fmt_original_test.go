package render

import "testing"

func TestOriginalKeenetic(t *testing.T) {
	cases := []struct {
		json string
		want bool
	}{
		{`{"manufacturer":"Keenetic Ltd.","vendor":"Keenetic","model":"Hero 4G","device":"Hero 4G","hw_id":"KN-2310","title":"5.1.10","sandbox":"stable"}`, true},
		{`{"manufacturer":"Keenetic Ltd.","model":"Cudy WBR3000UAX","hw_id":"KN-3811","title":"5.1.10"}`, false},
		{`{"manufacturer":"Cudy","vendor":"Cudy","model":"WBR3000UAX","hw_id":"KN-3811"}`, false},
		{`{"vendor":"Keenetic","model":"Giga","title":"5.1.10 port"}`, false},
		{`{"release":"5.1.10"}`, false},
		{`not json`, false},
	}
	for _, c := range cases {
		if got := ParseVersion([]byte(c.json)).OriginalKeenetic(); got != c.want {
			t.Errorf("%s: got %v want %v", c.json, got, c.want)
		}
	}
}
