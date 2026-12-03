package pairing

import (
	"strings"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func mk(expect int64, ttl time.Duration, fails int) (*Pairing, *clock) {
	c := &clock{time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	i := byte(0)
	rnd := func(b []byte) (int, error) { b[0] = i; i += 7; return 1, nil }
	return newWith(expect, ttl, fails, c.now, rnd), c
}

func TestCodeFormat(t *testing.T) {
	p := New(0, 0, 0)
	if len(p.Code()) != CodeLen {
		t.Fatalf("длина %d", len(p.Code()))
	}
	for _, r := range p.Code() {
		if !strings.ContainsRune(alphabet, r) {
			t.Fatalf("символ %q вне алфавита", r)
		}
	}
	if strings.ContainsAny(alphabet, "0O1IL") {
		t.Fatal("похожие символы в алфавите")
	}
	if q := New(0, 0, 0); q.Code() == p.Code() {
		t.Fatal("два кода подряд совпали")
	}
	if got := p.Link("my_bot"); got != "https://t.me/my_bot?start="+p.Code() {
		t.Fatal(got)
	}
}

func TestDefaults(t *testing.T) {
	p := New(0, 0, 0)
	if p.maxFail != DefaultMaxFail || p.expires.Sub(time.Now()) > DefaultTTL {
		t.Fatalf("умолчания: %+v", p)
	}
}

func TestBindFirstSenderAndBurn(t *testing.T) {
	p, _ := mk(0, time.Minute, 3)
	if r := p.Handle(42, true, "/start "+strings.ToLower(p.Code())); r != Bound || p.OwnerID != 42 {
		t.Fatalf("%v owner=%d", r, p.OwnerID)
	}
	// код сгорел: второй аккаунт с тем же кодом не привяжется
	if r := p.Handle(77, true, "/start "+p.Code()); r != Locked || p.OwnerID != 42 {
		t.Fatalf("повторное использование: %v owner=%d", r, p.OwnerID)
	}
	if !p.Done() {
		t.Fatal("должен быть Done")
	}
}

func TestStartWithBotSuffix(t *testing.T) {
	p, _ := mk(0, time.Minute, 3)
	if r := p.Handle(5, true, "/start@my_bot "+p.Code()); r != Bound {
		t.Fatal(r)
	}
}

func TestExpectedUser(t *testing.T) {
	p, _ := mk(100, time.Minute, 5)
	if r := p.Handle(999, true, "/start "+p.Code()); r != WrongUser {
		t.Fatalf("чужой с верным кодом: %v", r)
	}
	if p.OwnerID != 0 {
		t.Fatal("владелец не должен быть назначен")
	}
	if r := p.Handle(100, true, "/start "+p.Code()); r != Bound || p.OwnerID != 100 {
		t.Fatalf("ожидаемый ID: %v", r)
	}
}

func TestExpectedUserStillNeedsCode(t *testing.T) {
	p, _ := mk(100, time.Minute, 5)
	if r := p.Handle(100, true, "/start"); r != NeedCode || p.OwnerID != 0 {
		t.Fatalf("без кода привязки быть не должно: %v", r)
	}
	if r := p.Handle(100, true, "/start WRONG123"); r != WrongCode {
		t.Fatal(r)
	}
}

func TestAttemptsLimit(t *testing.T) {
	p, _ := mk(0, time.Minute, 3)
	for i := 0; i < 3; i++ {
		if r := p.Handle(1, true, "/start AAAAAAAA"); r != WrongCode {
			t.Fatalf("попытка %d: %v", i, r)
		}
	}
	if p.Remaining() != 0 {
		t.Fatal(p.Remaining())
	}
	// после лимита даже верный код не принимается
	if r := p.Handle(1, true, "/start "+p.Code()); r != Locked || p.OwnerID != 0 {
		t.Fatalf("после лимита: %v", r)
	}
}

func TestTTL(t *testing.T) {
	p, c := mk(0, 10*time.Minute, 5)
	c.t = c.t.Add(9*time.Minute + 59*time.Second)
	if p.Done() {
		t.Fatal("рано")
	}
	c.t = c.t.Add(2 * time.Second)
	if r := p.Handle(1, true, "/start "+p.Code()); r != Expired || p.OwnerID != 0 {
		t.Fatalf("после TTL: %v", r)
	}
	if !p.Done() {
		t.Fatal("Done после TTL")
	}
}

func TestIgnored(t *testing.T) {
	p, _ := mk(0, time.Minute, 2)
	for _, tc := range []struct {
		priv bool
		text string
	}{{true, "привет"}, {true, ""}, {true, "/help"}, {false, "/start " + p.Code()}} {
		if r := p.Handle(1, tc.priv, tc.text); r != Ignored {
			t.Fatalf("%+v: %v", tc, r)
		}
	}
	if p.Remaining() != 2 {
		t.Fatal("игнорируемое не должно тратить попытки")
	}
}
