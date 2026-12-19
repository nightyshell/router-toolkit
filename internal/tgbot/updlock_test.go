package tgbot

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type updFake struct {
	mu       sync.Mutex
	began    int
	ended    int
	progress []int64
	release  chan struct{}
	fail     bool
	runs     int
}

func updBot(t *testing.T, f *updFake) (*Bot, *mockTG) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.Hooks.DebugAllowed = func(int64) bool { return true }
	b.Hooks.UpdateCheck = func(context.Context) (UpdateInfo, error) {
		return UpdateInfo{Current: "v0.1.20-dev", Latest: "v0.1.21-dev", Newer: true}, nil
	}
	b.Hooks.UpdateRun = func(ctx context.Context, tag string, out io.Writer) error {
		f.mu.Lock()
		f.runs++
		f.mu.Unlock()
		io.WriteString(out, "скачиваю\n")
		if f.release != nil {
			<-f.release
		}
		if f.fail {
			return errors.New("сумма не совпала")
		}
		return nil
	}
	b.Hooks.BeginUpdate = func(chat, msg int64, tag string) bool { f.mu.Lock(); f.began++; f.mu.Unlock(); return true }
	b.Hooks.EndUpdate = func() { f.mu.Lock(); f.ended++; f.mu.Unlock() }
	b.Hooks.UpdateProgress = func(chat, msg int64) { f.mu.Lock(); f.progress = append(f.progress, msg); f.mu.Unlock() }
	b.Hooks.UpdateCurrent = func() string { return "v0.1.20-dev" }
	b.Hooks.Devices = (&fakeHooks{}).hooks().Devices
	return b, m
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("не дождались: %s", what)
}

func TestUpdateProgressHasNoButtonsAndBlocksInput(t *testing.T) {
	f := &updFake{release: make(chan struct{})}
	b, m := updBot(t, f)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "w:suy:v0.1.21-dev"))
	waitFor(t, "обновление запущено", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.runs == 1 })
	if !b.updating() || f.began != 1 {
		t.Fatalf("пауза не включена: %v %d", b.updating(), f.began)
	}
	// все сообщения о ходе — без кнопок
	checkNoButtons := func() {
		for _, c := range m.all() {
			if (c.Method == "editMessageText" || c.Method == "sendMessage") && strings.Contains(c.Form["text"], "Обновление rtk до") {
				if kb := c.Form["reply_markup"]; kb != "" && kb != `{"inline_keyboard":[]}` {
					t.Errorf("кнопки на сообщении о ходе обновления: %s", kb)
				}
			}
		}
	}
	checkNoButtons()

	before := len(m.all())
	// кнопка: только всплывающий ответ, ничего не выполняется и новых сообщений нет
	b.dispatch(ctx, cb(10, 101, "dv:"))
	b.dispatch(ctx, cb(10, 101, "home:"))
	ans := m.callsOf("answerCallbackQuery")
	if len(ans) == 0 || !strings.Contains(ans[len(ans)-1].Form["text"], "Идёт обновление rtk") {
		t.Fatalf("кнопка не получила подсказку: %v", ans)
	}
	for _, c := range m.all()[before:] {
		if c.Method == "editMessageText" || c.Method == "sendMessage" {
			t.Errorf("во время обновления отправлено/изменено сообщение: %s %s", c.Method, c.Form["text"])
		}
	}
	// повторный запуск обновления
	b.dispatch(ctx, cb(10, 101, "w:suy:v0.1.21-dev"))
	time.Sleep(50 * time.Millisecond)
	f.mu.Lock()
	runs := f.runs
	f.mu.Unlock()
	if runs != 1 {
		t.Fatalf("второе обновление запущено: %d", runs)
	}
	// текст и команды: одно короткое сообщение, повтор не спамит
	b.dispatch(ctx, txtID(10, 90, "/menu"))
	b.dispatch(ctx, txtID(10, 91, "/status"))
	b.dispatch(ctx, txtID(10, 92, "привет"))
	n := 0
	for _, c := range m.callsOf("sendMessage") {
		if strings.Contains(c.Form["text"], "Идёт обновление rtk") {
			n++
			if kb := c.Form["reply_markup"]; kb != "" && kb != `{"inline_keyboard":[]}` {
				t.Errorf("кнопки у ответа «идёт обновление»: %s", kb)
			}
		}
		if strings.Contains(c.Form["text"], "Списки клиентов") {
			t.Errorf("команда выполнена во время обновления")
		}
	}
	if n != 1 {
		t.Fatalf("сообщений «идёт обновление»: %d", n)
	}

	close(f.release)
	waitFor(t, "итог хода", func() bool {
		c, _ := m.last("editMessageText")
		return strings.Contains(c.Form["text"], "перезапускается")
	})
	checkNoButtons()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.progress) != 1 || f.progress[0] == 0 || f.ended != 0 || !b.updating() {
		t.Fatalf("после успеха: progress=%v ended=%d updating=%v", f.progress, f.ended, b.updating())
	}
}

func TestUpdateFailureClearsLockAndShowsMenu(t *testing.T) {
	f := &updFake{fail: true}
	b, m := updBot(t, f)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "w:suy:v0.1.21-dev"))
	waitFor(t, "сообщение о неудаче", func() bool {
		c, _ := m.last("editMessageText")
		return strings.Contains(c.Form["text"], "не удалось")
	})
	c, _ := m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "⚠️ Обновление не удалось, вернулась v0.1.20-dev") || !strings.Contains(c.Form["reply_markup"], "Меню") {
		t.Fatalf("%v", c.Form)
	}
	if b.updating() || f.ended != 1 {
		t.Fatalf("блокировка не снята: updating=%v ended=%d", b.updating(), f.ended)
	}
	// бот снова отвечает
	b.dispatch(ctx, cb(10, 101, "dv:"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "Списки клиентов") {
		t.Fatalf("после неудачи бот не отвечает: %s", c.Form["text"])
	}
}

func TestEditOrSendFallsBackToNewMessage(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	menu := [][][2]string{{{"🏠 Меню", "nm:"}}}
	if !b.EditOrSend(context.Background(), 10, 55, "✅ <b>rtk обновлён v0.1.20-dev → v0.1.21-dev</b>", menu) {
		t.Fatal("правка не удалась")
	}
	e, _ := m.last("editMessageText")
	if e.Form["message_id"] != "55" || !strings.Contains(e.Form["reply_markup"], "nm:") {
		t.Fatalf("%v", e.Form)
	}
}

func TestEditOrSendWhenEditFails(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	m.fail = func(c call) string {
		if c.Method == "editMessageText" {
			return "Bad Request: message to edit not found"
		}
		return ""
	}
	if !b.EditOrSend(context.Background(), 10, 55, "✅ rtk обновлён", [][][2]string{{{"🏠 Меню", "nm:"}}}) {
		t.Fatal("не доставлено")
	}
	s, ok := m.last("sendMessage")
	if !ok || !strings.Contains(s.Form["reply_markup"], "nm:") {
		t.Fatalf("новое сообщение не отправлено: %v", s.Form)
	}
}

func TestUpdatePauseAutoExpires(t *testing.T) {
	oldMax := updPauseMax
	updPauseMax = 40 * time.Millisecond
	defer func() { updPauseMax = oldMax }()

	ended := 0
	b := &Bot{Hooks: Hooks{EndUpdate: func() { ended++ }}}
	if !b.beginUpdate(1, 2, "v0.1.25-dev") {
		t.Fatal("beginUpdate failed")
	}
	if !b.updating() {
		t.Fatal("expected updating=true immediately")
	}
	time.Sleep(60 * time.Millisecond)
	if b.updating() {
		t.Fatal("expected update pause to auto-expire")
	}
	if ended != 1 {
		t.Fatalf("expected EndUpdate called once, got %d", ended)
	}
}
