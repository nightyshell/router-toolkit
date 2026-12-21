package tunnel

import "testing"

func TestCanOfferCloudflared(t *testing.T) {
	ok := CFEnv{TotalMB: 480, AvailMB: 200, OptFreeMB: 40}
	cases := []struct {
		name   string
		up     bool
		e      CFEnv
		offer  bool
		reason bool
	}{
		{"всё есть, туннели упали", false, ok, true, false},
		{"другой туннель поднялся", true, ok, false, false},
		{"мало памяти всего", false, CFEnv{TotalMB: 240, AvailMB: 150, OptFreeMB: 40}, false, true},
		{"мало свободной памяти", false, CFEnv{TotalMB: 480, AvailMB: 60, OptFreeMB: 40}, false, true},
		{"мало места и нет USB", false, CFEnv{TotalMB: 480, AvailMB: 200, OptFreeMB: 10}, false, true},
		{"мало места, но есть USB", false, CFEnv{TotalMB: 480, AvailMB: 200, OptFreeMB: 10, USB: "/tmp/mnt/X", USBFreeMB: 500}, true, false},
		{"уже установлен, места нет", false, CFEnv{TotalMB: 480, AvailMB: 200, Installed: true}, true, false},
		{"установлен, но мало памяти", false, CFEnv{TotalMB: 240, AvailMB: 200, Installed: true}, false, true},
	}
	for _, c := range cases {
		o, why := CanOfferCloudflared(c.up, c.e)
		if o != c.offer || (why != "") != c.reason {
			t.Errorf("%s: %v %q", c.name, o, why)
		}
	}
}

func TestCFPlacePrefersUSB(t *testing.T) {
	if u, ok := CFPlace(CFEnv{OptFreeMB: 100, USB: "/u", USBFreeMB: 100}); !u || !ok {
		t.Fatal("USB есть — ставим на USB, даже если в /opt место есть")
	}
	if u, ok := CFPlace(CFEnv{OptFreeMB: 100, USB: "/u", USBFreeMB: 5}); u || !ok {
		t.Fatal("USB полон — во встроенную")
	}
	if _, ok := CFPlace(CFEnv{OptFreeMB: 5}); ok {
		t.Fatal("некуда")
	}
}
