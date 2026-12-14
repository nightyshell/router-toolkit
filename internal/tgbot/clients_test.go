package tgbot

import (
	"context"
	"strings"
	"testing"
)

func clientsBot(t *testing.T, owner bool) (*Bot, *mockTG, *fakeHooks) {
	m := newMock(t)
	b := newTestBot(t, m)
	fh := &fakeHooks{}
	b.Hooks = fh.hooks()
	b.Hooks.DebugAllowed = func(int64) bool { return owner }
	return b, m, fh
}

func lastEdit(m *mockTG) (text, kb string) {
	e, _ := m.last("editMessageText")
	return e.Form["text"], e.Form["reply_markup"]
}

const (
	macPhone  = "02:00:00:00:00:11"
	macTV     = "00:00:00:00:00:12"
	macLaptop = "00:00:00:00:00:13"
	macNAS    = "00:00:00:00:00:14"
)

func TestClientsHubAndLists(t *testing.T) {
	b, m, _ := clientsBot(t, true)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "dv:"))
	text, kb := lastEdit(m)
	for _, w := range []string{"Списки клиентов", "Незарегистрированные: <b>1</b>", "В сети: <b>1/2</b>", "Заблокированные: <b>1</b>"} {
		if !strings.Contains(text, w) {
			t.Errorf("хаб: нет %q в %s", w, text)
		}
	}
	for _, w := range []string{"cl:l:u:0", "cl:l:r:0", "cl:l:b:0"} {
		if !strings.Contains(kb, w) {
			t.Errorf("хаб: нет кнопки %s", w)
		}
	}
	// зарегистрированные: по умолчанию только в сети, счётчик «В сети: 1/2»
	b.dispatch(ctx, cb(10, 101, "cl:l:r:0"))
	text, kb = lastEdit(m)
	if !strings.Contains(text, "В сети: <b>1/2</b>") || !strings.Contains(text, "laptop") || strings.Contains(text, "nas") {
		t.Fatalf("список зарегистрированных: %s", text)
	}
	if !strings.Contains(text, "↓9 ГБ") && !strings.Contains(text, "↓") || !strings.Contains(text, "Гости") {
		t.Errorf("строка клиента без трафика/политики: %s", text)
	}
	if !strings.Contains(kb, "cl:c:"+macLaptop) || !strings.Contains(kb, "Показать клиентов не в сети") {
		t.Fatalf("кнопки: %s", kb)
	}
	b.dispatch(ctx, cb(10, 101, "cl:t:r"))
	text, kb = lastEdit(m)
	if !strings.Contains(text, "nas") || !strings.Contains(kb, "Скрыть клиентов не в сети") {
		t.Fatalf("после переключателя: %s %s", text, kb)
	}
	// незарегистрированные: флаг приватного MAC
	b.dispatch(ctx, cb(10, 101, "cl:l:u:0"))
	text, _ = lastEdit(m)
	if !strings.Contains(text, "phone") || !strings.Contains(text, "🕶") || !strings.Contains(text, "5 ГГц") {
		t.Fatalf("незарегистрированные: %s", text)
	}
	// заблокированные
	b.dispatch(ctx, cb(10, 101, "cl:l:b:0"))
	text, _ = lastEdit(m)
	if !strings.Contains(text, "tv") || !strings.Contains(text, "Без доступа в интернет") {
		t.Fatalf("заблокированные: %s", text)
	}
	lintTexts(t, m)
}

func TestClientCardButtons(t *testing.T) {
	b, m, _ := clientsBot(t, true)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "cl:c:"+macPhone))
	text, kb := lastEdit(m)
	for _, w := range []string{"✅ Зарегистрировать", "🛡 Политика доступа", "📶 Диапазон Wi-Fi", "Заблокировать интернет"} {
		if !strings.Contains(kb, w) {
			t.Errorf("карточка незарегистрированного: нет %q", w)
		}
	}
	if !strings.Contains(text, "Приватный MAC") || !strings.Contains(text, "Wi-Fi 5 ГГц · TestNet") || !strings.Contains(text, "Отправлено клиентом") {
		t.Errorf("карточка: %s", text)
	}
	b.dispatch(ctx, cb(10, 101, "cl:c:"+macLaptop))
	text, kb = lastEdit(m)
	for _, w := range []string{"Изменить", "Удалить регистрацию"} {
		if !strings.Contains(kb, w) {
			t.Errorf("карточка зарегистрированного: нет %q", w)
		}
	}
	if strings.Contains(kb, "Зарегистрировать") || !strings.Contains(text, "порт 1") {
		t.Errorf("карточка зарегистрированного: %s %s", text, kb)
	}
	b.dispatch(ctx, cb(10, 101, "cl:c:"+macTV))
	_, kb = lastEdit(m)
	if !strings.Contains(kb, "Разрешить интернет") {
		t.Errorf("у заблокированного нет «Разрешить»: %s", kb)
	}
}

func TestClientRegisterFlow(t *testing.T) {
	b, m, fh := clientsBot(t, true)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "cl:rg:"+macPhone))
	text, kb := lastEdit(m)
	if !strings.Contains(text, "Регистрация") || !strings.Contains(kb, "Имя по умолчанию: phone") {
		t.Fatalf("%s %s", text, kb)
	}
	b.dispatch(ctx, txtID(10, 90, "Телефон Пети"))
	if len(fh.clOps) != 1 || fh.clOps[0] != macPhone+" register Телефон Пети" {
		t.Fatalf("ops=%v", fh.clOps)
	}
	// имя по умолчанию кнопкой
	b.dispatch(ctx, cb(10, 101, "cl:rd:"+macPhone))
	if got := fh.clOps[len(fh.clOps)-1]; got != macPhone+" register phone" {
		t.Fatalf("%q", got)
	}
}

func TestClientDeleteNeedsConfirmation(t *testing.T) {
	b, m, fh := clientsBot(t, true)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "cl:ur:"+macLaptop))
	text, kb := lastEdit(m)
	if !strings.Contains(text, "Удалить регистрацию") || len(fh.clOps) != 0 || !strings.Contains(kb, "cl:uy:"+macLaptop) {
		t.Fatalf("подтверждение: %s %s %v", text, kb, fh.clOps)
	}
	b.dispatch(ctx, cb(10, 101, "cl:uy:"+macLaptop))
	if len(fh.clOps) != 1 || fh.clOps[0] != macLaptop+" unregister " {
		t.Fatalf("%v", fh.clOps)
	}
}

func TestClientPolicyPick(t *testing.T) {
	b, m, fh := clientsBot(t, true)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "cl:po:"+macLaptop))
	text, kb := lastEdit(m)
	for _, w := range []string{"Политика по умолчанию", "по умолчанию сегмента", "Без доступа в интернет", "✔ Гости", "Дети"} {
		if !strings.Contains(kb, w) {
			t.Errorf("политики: нет %q в %s", w, kb)
		}
	}
	_ = text
	// индексы: 0 умолчание, 1 сегмент, 2 deny, 3 Policy0, 4 Policy1
	b.dispatch(ctx, cb(10, 101, "cl:pa:"+macLaptop+":4"))
	b.dispatch(ctx, cb(10, 101, "cl:po:"+macLaptop))
	b.dispatch(ctx, cb(10, 101, "cl:pa:"+macLaptop+":2"))
	b.dispatch(ctx, cb(10, 101, "cl:po:"+macLaptop))
	b.dispatch(ctx, cb(10, 101, "cl:pa:"+macLaptop+":0"))
	want := []string{macLaptop + " policy Policy1", macLaptop + " policy deny", macLaptop + " policy "}
	if strings.Join(fh.clOps, "|") != strings.Join(want, "|") {
		t.Fatalf("ops=%v", fh.clOps)
	}
}

func TestClientBandAndVHT(t *testing.T) {
	b, m, fh := clientsBot(t, true)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "cl:bd:"+macPhone))
	_, kb := lastEdit(m)
	for _, w := range []string{"Оба диапазона", "Только 2,4 ГГц", "✔ Только 5 ГГц", "VHT"} {
		if !strings.Contains(kb, w) {
			t.Errorf("диапазон: нет %q", w)
		}
	}
	b.dispatch(ctx, cb(10, 101, "cl:ba:"+macPhone+":2.4"))
	b.dispatch(ctx, cb(10, 101, "cl:vh:"+macPhone+":on"))
	b.dispatch(ctx, cb(10, 101, "cl:ba:"+macPhone+":both"))
	want := macPhone + " band 2.4|" + macPhone + " vht on|" + macPhone + " band both"
	if strings.Join(fh.clOps, "|") != want {
		t.Fatalf("ops=%v", fh.clOps)
	}
	b.dispatch(ctx, cb(10, 101, "cl:ba:"+macPhone+":7")) // мусор игнорируется
	if len(fh.clOps) != 3 {
		t.Fatalf("мусорный диапазон применён: %v", fh.clOps)
	}
}

func TestClientSettings(t *testing.T) {
	b, m, fh := clientsBot(t, true)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "cl:st:"+macLaptop))
	text, kb := lastEdit(m)
	for _, w := range []string{"Имя: laptop", "Политика: Гости", "Расписание: работает постоянно", "Приоритет: 6 Нормальный (по умолчанию)",
		"Лимит скорости: выкл", "Постоянный IP: нет", "Порты UPnP: нет правил"} {
		if !strings.Contains(kb, w) {
			t.Errorf("настройки: нет %q в %s", w, kb)
		}
	}
	if !strings.Contains(text, "Настройки клиента") {
		t.Errorf("%s", text)
	}
	// приоритет, расписание
	b.dispatch(ctx, cb(10, 101, "cl:pi:"+macLaptop+":3"))
	b.dispatch(ctx, cb(10, 101, "cl:sc:"+macLaptop))
	b.dispatch(ctx, cb(10, 101, "cl:sa:"+macLaptop+":1"))
	// ограничение скорости: спрашиваем значение
	b.dispatch(ctx, cb(10, 101, "cl:ln:"+macLaptop))
	text, _ = lastEdit(m)
	if !strings.Contains(text, "Мбит") || !strings.Contains(text, "Кбит") {
		t.Errorf("запрос лимита: %s", text)
	}
	b.dispatch(ctx, txtID(10, 91, "5 Мбит/с"))
	// постоянный IP: закрепить текущий; затем свой
	b.dispatch(ctx, cb(10, 101, "cl:ic:"+macLaptop))
	b.dispatch(ctx, cb(10, 101, "cl:in:"+macLaptop))
	b.dispatch(ctx, txtID(10, 92, "192.168.10.50"))
	b.dispatch(ctx, cb(10, 101, "cl:wk:"+macLaptop))
	want := []string{"priority 3", "schedule night", "limit 5 Мбит/с", "ip 192.168.10.13", "ip 192.168.10.50", "wake "}
	var got []string
	for _, o := range fh.clOps {
		got = append(got, strings.TrimPrefix(o, macLaptop+" "))
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ops=%v", got)
	}
	// UPnP — только чтение
	b.dispatch(ctx, cb(10, 101, "cl:up:"+macLaptop))
	text, _ = lastEdit(m)
	if !strings.Contains(text, "Нет правил") {
		t.Errorf("upnp: %s", text)
	}
	lintTexts(t, m)
}

func TestClientBlockAndRenameUseDeviceOp(t *testing.T) {
	b, m, fh := clientsBot(t, true)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "cl:bk:"+macLaptop))
	text, _ := lastEdit(m)
	if !strings.Contains(text, "Заблокировать интернет для «laptop»?") || len(fh.devOps) != 0 {
		t.Fatalf("подтверждение до действия: %s", text)
	}
	b.dispatch(ctx, cb(10, 101, "cl:bg:"+macLaptop))
	b.dispatch(ctx, cb(10, 101, "cl:ok:"+macTV))
	b.dispatch(ctx, cb(10, 101, "cl:rn:"+macLaptop))
	_, kb := lastEdit(m)
	if !strings.Contains(kb, "Разбудить по сети") {
		t.Errorf("в имени нет «Разбудить по сети»: %s", kb)
	}
	b.dispatch(ctx, txtID(10, 90, "Ноут"))
	want := macLaptop + " deny |" + macTV + " permit |" + macLaptop + " rename Ноут"
	if strings.Join(fh.devOps, "|") != want {
		t.Fatalf("%v", fh.devOps)
	}
}

func TestClientRouterErrorShown(t *testing.T) {
	b, m, fh := clientsBot(t, true)
	fh.opErr = "роутер отклонил команду «ip hotspot host x deny»: Argument parse error"
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "cl:bg:"+macLaptop))
	text, _ := lastEdit(m)
	if !strings.Contains(text, "Роутер не принял изменение") || !strings.Contains(text, "Argument parse error") {
		t.Fatalf("ошибка роутера не показана: %s", text)
	}
}

func TestClientNonOwnerReadOnly(t *testing.T) {
	b, m, fh := clientsBot(t, false)
	ctx := context.Background()
	// просмотр доступен
	b.dispatch(ctx, cb(10, 101, "cl:l:r:0"))
	text, _ := lastEdit(m)
	if !strings.Contains(text, "laptop") {
		t.Fatal(text)
	}
	b.dispatch(ctx, cb(10, 101, "cl:c:"+macLaptop))
	text, kb := lastEdit(m)
	if strings.Contains(kb, "Удалить регистрацию") || strings.Contains(kb, "Заблокировать") || !strings.Contains(text, "только владелец") {
		t.Fatalf("кнопки изменения у не владельца: %s %s", text, kb)
	}
	// прямые вызовы (устаревшие/подделанные кнопки) отклоняются
	for _, d := range []string{"cl:bg:" + macLaptop, "cl:uy:" + macLaptop, "cl:rd:" + macPhone, "cl:pa:" + macLaptop + ":2", "cl:ba:" + macPhone + ":5", "cl:wk:" + macLaptop, "cl:ln:" + macLaptop} {
		b.dispatch(ctx, cb(10, 101, d))
		text, _ = lastEdit(m)
		if !strings.Contains(text, "только владелец") {
			t.Errorf("%s: не отказано: %s", d, text)
		}
	}
	if len(fh.devOps)+len(fh.clOps) != 0 {
		t.Fatalf("не владелец изменил настройки: %v %v", fh.devOps, fh.clOps)
	}
}

func TestNotifyClientButtons(t *testing.T) {
	b, m, _ := clientsBot(t, true)
	b.Allowed = map[int64]bool{10: true}
	if err := b.NotifyClient(context.Background(), "🆕 <b>Новое устройство</b>", macPhone); err != nil {
		t.Fatal(err)
	}
	s, _ := m.last("sendMessage")
	for _, w := range []string{"cl:rg:" + macPhone, "cl:po:" + macPhone, "cl:bd:" + macPhone, "cl:bk:" + macPhone} {
		if !strings.Contains(s.Form["reply_markup"], w) {
			t.Errorf("уведомление: нет кнопки %s", w)
		}
	}
	// не владельцу — только карточка
	b.Hooks.DebugAllowed = func(int64) bool { return false }
	_ = b.NotifyClient(context.Background(), "x", macPhone)
	s, _ = m.last("sendMessage")
	if strings.Contains(s.Form["reply_markup"], "cl:rg:") || !strings.Contains(s.Form["reply_markup"], "cl:c:") {
		t.Errorf("уведомление не владельцу: %s", s.Form["reply_markup"])
	}
}
