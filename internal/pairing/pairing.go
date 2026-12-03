// Package pairing: привязка владельца к роутеру одноразовым кодом.
//
// Бот не может писать первым, а @username — не идентификатор (его можно сменить,
// бот по нему не отправит сообщение), поэтому владелец = числовой Telegram user ID.
// Код: 8 символов, TTL, ограниченное число неудачных попыток, сгорает после успеха.
package pairing

import (
	"crypto/rand"
	"crypto/subtle"
	"strings"
	"time"
)

// Алфавит без похожих символов (0/O, 1/I/L): 31 символ, 31^8 ≈ 2^39.6 вариантов;
// при лимите попыток перебор невозможен. Допустим как параметр deep link t.me/<bot>?start=<код>.
const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

const (
	CodeLen        = 8
	DefaultTTL     = 10 * time.Minute
	DefaultMaxFail = 5
)

type Result int

const (
	Ignored   Result = iota // не /start или чужой чат: не отвечаем и не считаем попытку
	NeedCode                // /start без кода: подсказка
	Bound                   // успех
	WrongCode               // неверный код (попытка засчитана)
	WrongUser               // код верный, но от другого аккаунта (попытка засчитана)
	Expired                 // TTL вышел
	Locked                  // исчерпаны попытки или код уже использован
)

func (r Result) String() string {
	return [...]string{"ignored", "need-code", "bound", "wrong-code", "wrong-user", "expired", "locked"}[r]
}

type Pairing struct {
	code    string
	expires time.Time
	maxFail int
	fails   int
	expect  int64 // 0 = подойдёт первый приславший верный код
	used    bool
	now     func() time.Time

	OwnerID int64 // после Bound
}

// New: expect — заранее введённый Telegram ID (0 = любой). rnd/now можно подменить в тестах.
func New(expect int64, ttl time.Duration, maxFail int) *Pairing {
	return newWith(expect, ttl, maxFail, time.Now, rand.Reader.Read)
}

func newWith(expect int64, ttl time.Duration, maxFail int, now func() time.Time, rnd func([]byte) (int, error)) *Pairing {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if maxFail <= 0 {
		maxFail = DefaultMaxFail
	}
	return &Pairing{code: genCode(rnd), expires: now().Add(ttl), maxFail: maxFail, expect: expect, now: now}
}

func genCode(rnd func([]byte) (int, error)) string {
	var sb strings.Builder
	buf := make([]byte, 1)
	for sb.Len() < CodeLen {
		if _, err := rnd(buf); err != nil {
			panic("pairing: нет случайных данных: " + err.Error())
		}
		// отбраковка хвоста, чтобы не было смещения по модулю
		if int(buf[0]) >= 256-256%len(alphabet) {
			continue
		}
		sb.WriteByte(alphabet[int(buf[0])%len(alphabet)])
	}
	return sb.String()
}

func (p *Pairing) Code() string           { return p.code }
func (p *Pairing) Expires() time.Time     { return p.expires }
func (p *Pairing) Remaining() int         { return max(p.maxFail-p.fails, 0) }
func (p *Pairing) Done() bool             { return p.used || p.fails >= p.maxFail || p.now().After(p.expires) }
func (p *Pairing) Link(bot string) string { return "https://t.me/" + bot + "?start=" + p.code }

// Handle разбирает входящее сообщение: user — ID отправителя, private — чат личный.
func (p *Pairing) Handle(user int64, private bool, text string) Result {
	f := strings.Fields(text)
	if !private || len(f) == 0 {
		return Ignored
	}
	cmd := strings.SplitN(f[0], "@", 2)[0]
	if cmd != "/start" {
		return Ignored
	}
	if p.used || p.fails >= p.maxFail {
		return Locked
	}
	if p.now().After(p.expires) {
		return Expired
	}
	if len(f) < 2 {
		return NeedCode
	}
	got := strings.ToUpper(strings.TrimSpace(f[1]))
	if subtle.ConstantTimeCompare([]byte(got), []byte(p.code)) != 1 {
		p.fails++
		return WrongCode
	}
	if p.expect != 0 && user != p.expect {
		p.fails++
		return WrongUser
	}
	p.used = true // код сгорает
	p.OwnerID = user
	return Bound
}
