package tgbot

import (
	"context"
	"strings"
	"testing"
)

func lastKB(m *mockTG) string {
	c, _ := m.last("editMessageText")
	return labels(c)
}

func TestMenuBadgeAndBannerOff(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.Username = "rtkbot"
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	s, _ := m.last("sendMessage")
	if !strings.Contains(labels(s), "🔔 Уведомления=nc:") {
		t.Fatalf("меню: %s", labels(s))
	}
	b.PostNotice(ctx, 1, "a", "debug", "🔄 a")
	b.PostNotice(ctx, 1, "b", "access_web", "🔄 b")
	if !strings.Contains(lastKB(m), "🔔 Уведомления (2)=nc:") || !strings.Contains(lastEditText(m), "<blockquote expandable>") {
		t.Fatalf("баннер вкл: %s / %q", lastKB(m), lastEditText(m))
	}
	var saved []bool
	b.Hooks.SetBanner = func(on bool) error { saved = append(saved, on); return nil }
	b.Hooks.Notify = func() []NotifyKind { return nil }
	p := b.panelOf(1)
	b.onButton(ctx, 1, p, "nc:banner")
	if len(saved) != 1 || saved[0] || !strings.Contains(lastKB(m), "📌 Баннер сверху: выкл=nc:banner") ||
		!strings.Contains(lastKB(m), "⚙️ Настройки алертов=w:nf:") {
		t.Fatalf("переключение: %v %s", saved, lastKB(m))
	}
	b.onButton(ctx, 1, p, "m:🌍 Доменное имя и доступ")
	b.PostNotice(ctx, 1, "c", "debug", "🔄 c")
	if strings.Contains(lastEditText(m), "blockquote") || !strings.Contains(lastKB(m), "🏠 Меню · 🔔 1") &&
		!strings.Contains(lastKB(m), "Меню · 🔔 1") {
		t.Fatalf("баннер выкл: %q / %s", lastEditText(m), lastKB(m))
	}
	b.onButton(ctx, 1, p, "nc:banner")
	if len(saved) != 2 || !saved[1] {
		t.Fatal("включение сохраняется")
	}
}

func TestDismissKeepsHistoryAndClear(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.Username = "rtkbot"
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	p := b.panelOf(1)
	for i := 0; i < 3; i++ { // повтор темы — одна запись в истории
		b.PostNotice(ctx, 1, "rot:debug", "debug", "🔄 <b>Обновились адреса отладки</b>")
	}
	b.PostNotice(ctx, 1, "x", "", "⌛ x &amp; y")
	b.onText(ctx, 1, 900, "/start notif_clear")
	if b.unread(1) != 0 || strings.Contains(lastEditText(m), "blockquote") {
		t.Fatal("✕ Скрыть — прочитано, баннера нет")
	}
	b.onButton(ctx, 1, p, "nc:")
	txt := lastEditText(m)
	if !strings.HasPrefix(txt, "🔔 <b>Уведомления</b>\n\n<code>") || strings.Count(txt, "Обновились адреса отладки") != 1 ||
		!strings.Contains(txt, "x &amp; y") || strings.Index(txt, "x &amp; y") > strings.Index(txt, "Обновились") {
		t.Fatalf("история: %q", txt)
	}
	b.PostNotice(ctx, 1, "y", "debug", "new one")
	b.onButton(ctx, 1, p, "nc:")
	if !strings.Contains(lastEditText(m), "(1 новых)") || !strings.Contains(lastEditText(m), `">↗️</a> 🆕 <code>`) || b.unread(1) != 0 {
		t.Fatalf("новые: %q", lastEditText(m))
	}
	b.onButton(ctx, 1, p, "nc:clear")
	if !strings.Contains(lastEditText(m), "Пока уведомлений нет.") || strings.Contains(lastKB(m), "Очистить") {
		t.Fatalf("очистка: %q", lastEditText(m))
	}
	b.Hooks.Notify = func() []NotifyKind { return nil }
	b.onButton(ctx, 1, p, "w:nf:")
	if !strings.Contains(lastKB(m), "◀️ Назад=nc:") {
		t.Fatalf("настройки алертов: назад в центр: %s", lastKB(m))
	}
	if m.count("sendMessage") != 1 {
		t.Fatal("всё в одном окне")
	}
}
