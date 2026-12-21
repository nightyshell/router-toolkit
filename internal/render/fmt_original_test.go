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
		// порт на Cudy: производитель «Keenetic», но модель — чужое железо
		{`{"manufacturer":"Keenetic Ltd.","vendor":"Keenetic","model":"WBR3000UAX (KN-3811)","title":"5.1.10","release":"5.01.C.10.0-0","sandbox":"stable","arch":"aarch64"}`, false},
		{`{"manufacturer":"Keenetic Ltd.","vendor":"Keenetic","model":"N6 AX1800 (KN-2311)","title":"5.1.10","sandbox":"stable"}`, false},
		{`{"vendor":"Keenetic","model":"BPI-R3 (KN-3811)"}`, false},
		{`{"vendor":"Keenetic","model":"Hopper (KN-3811)","title":"5.1.10","sandbox":"stable"}`, true},
		{`{"vendor":"Keenetic","model":"Ultra (KN-1811)","title":"4.3.6"}`, true},
		{`{"vendor":"Keenetic","model":"Giga (KN-1011)","title":"5.0.4"}`, true},
		{`{"vendor":"Keenetic","model":"Sprinter (KN-3711)","title":"5.1.10"}`, true},
		{`{"vendor":"Keenetic","model":"4G (KN-1212)","title":"4.1"}`, true},
		{`{"vendor":"Keenetic","model":"Keenetic Air (KN-1613)"}`, true},
		{`{"vendor":"Keenetic","model":"Nova (KN-9999)"}`, true}, // будущая модель словом — не ложный клон
		{`not json`, false},
	}
	for _, c := range cases {
		if got := ParseVersion([]byte(c.json)).OriginalKeenetic(); got != c.want {
			t.Errorf("%s: got %v want %v", c.json, got, c.want)
		}
	}
}
