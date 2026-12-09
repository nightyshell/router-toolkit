package tgbot

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// Сообщение сессии отладки не становится меню и не удаляется меню, а кнопка «🏠 Меню» под ним открывает новое меню.
func TestDetachedSessionMessageSurvivesMenu(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.state(10).kbGone = true
	b.Hooks.DebugAllowed = func(chat int64) bool { return true }
	b.Hooks.DebugAct = func(chat, msg int64, act string) {}

	b.dispatch(ctx, txtID(10, 50, "/menu"))
	panel := b.panelOf(10)
	const sess = 777
	// фоновая правка сообщения сессии
	b.EditDetached(10, sess, "сессия", [][][2]string{{{"🏠 Меню", "nm:"}}}, false)
	if b.panelOf(10) != panel {
		t.Fatal("правка сообщения сессии изменила панель")
	}
	// нажатие «Обновить» под сессией: панель по-прежнему меню
	b.dispatch(ctx, cb(10, sess, "dr:"))
	if b.panelOf(10) != panel {
		t.Fatal("кнопка сессии сменила панель")
	}
	// «🏠 Меню» под сессией: новое меню, сообщение сессии цело, прежнее меню удалено
	del := m.count("deleteMessage")
	b.dispatch(ctx, cb(10, sess, "nm:"))
	np := b.panelOf(10)
	if np == panel || np == sess {
		t.Fatalf("панель %d (было %d)", np, panel)
	}
	for _, c := range m.callsOf("deleteMessage")[del:] {
		if c.Form["message_id"] == itoa(sess) {
			t.Fatal("сообщение сессии удалено")
		}
	}
	// чужая кнопка под сообщением сессии (например, «Открыть снова») отвечает НОВЫМ сообщением, сессию не правит
	edits := len(m.callsOf("editMessageText"))
	sends := m.count("sendMessage")
	b.dispatch(ctx, cb(10, sess, "m:📊 Статус"))
	for _, c := range m.callsOf("editMessageText")[edits:] {
		if c.Form["message_id"] == itoa(sess) {
			t.Fatal("сообщение сессии переписано экраном меню")
		}
	}
	if m.count("sendMessage") != sends+1 {
		t.Fatal("ответ не отправлен новым сообщением")
	}
	if b.panelOf(10) == sess {
		t.Fatal("сессия стала панелью")
	}
	// и после перезапуска бота (память пуста) сообщение распознаётся по данным демона
	b2 := newTestBot(t, newMock(t))
	b2.Hooks.IsDetached = func(chat, msg int64) bool { return msg == sess }
	b2.setPanel(10, 5)
	b2.adoptPanel(ctx, 10, sess)
	if b2.panelOf(10) != 5 {
		t.Fatal("после перезапуска сессия забрала панель")
	}
}

func TestUpdateScreen(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.state(10).kbGone = true
	b.Hooks.DebugAllowed = func(chat int64) bool { return chat == 10 }
	var ran string
	b.Hooks.UpdateCheck = func(ctx context.Context) (UpdateInfo, error) {
		return UpdateInfo{Current: "v0.1.16-dev", Latest: "v0.1.17-dev", Notes: "**Новое**\n- кнопка меню", Newer: true}, nil
	}
	b.Hooks.UpdateRun = func(ctx context.Context, tag string, out io.Writer) error {
		ran = tag
		io.WriteString(out, "скачиваю\n")
		return nil
	}
	// раздел содержит кнопку
	b.dispatch(ctx, cb(10, 101, "m:🧩 Entware и rtk"))
	c, _ := m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "w:su:") {
		t.Fatalf("нет кнопки: %s", c.Form["reply_markup"])
	}
	// чужой чат
	b.dispatch(ctx, cb(20, 201, "w:suy:v0.1.17-dev"))
	if ran != "" {
		t.Fatal("чужой чат запустил обновление")
	}
	lastText := func(want string) (call, string) {
		var c call
		for i := 0; i < 200; i++ {
			c, _ = m.last("editMessageText")
			if strings.Contains(c.Form["text"], want) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		return c, c.Form["text"]
	}
	b.dispatch(ctx, cb(10, 101, "w:su:"))
	c, txt := lastText("Доступна")
	if !strings.Contains(txt, "v0.1.16-dev") || !strings.Contains(txt, "v0.1.17-dev") || !strings.Contains(txt, "Новое") ||
		!strings.Contains(c.Form["reply_markup"], "w:suy:v0.1.17-dev") || strings.Contains(txt, "**") {
		t.Fatalf("экран: %v", c.Form)
	}
	b.dispatch(ctx, cb(10, 101, "w:suy:v0.1.17-dev"))
	_, txt = lastText("перезапускается")
	if ran != "v0.1.17-dev" || !strings.Contains(txt, "скачиваю") || !strings.Contains(txt, "перезапускается") {
		t.Fatalf("ran=%q txt=%q", ran, txt)
	}
}
