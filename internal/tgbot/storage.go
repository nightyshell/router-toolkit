package tgbot

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/textx"
)

// Раздел «💾 Накопители и USB» — экраны рисует cmd/rtk (Hooks.StorageView), бот показывает их в одном окне
// с баннером и «хлебными крошками»; действия (sa:…) — только владелец, с живым ходом в том же окне.

const storageLogMax = 1200 // рун журнала действия на экране результата

var (
	progTick      = time.Second     // как часто проверять, не пора ли обновить экран хода
	progEvery     = 2 * time.Second // не чаще одной правки сообщения за это время
	progStage     = time.Second     // смена этапа показывается сразу, если с прошлой правки прошло столько
	storageActMax = 30 * time.Minute
	progClock     = time.Now // часы экрана хода (подменяются в тестах)
)

// storageScreen показывает экран path; note — HTML строки результата над ним.
func (b *Bot) storageScreen(ctx context.Context, chat, msg int64, path, note string) int64 {
	h, rows := b.Hooks.StorageView(ctx, path)
	if note != "" {
		first, rest, _ := strings.Cut(h, "\n")
		h = first + "\n\n" + note + "\n" + rest
	}
	route := "m:" + menu.Storage
	if path != "" {
		route = "sv:" + path
	}
	return b.renderView(ctx, chat, msg, route, view{h, true, toRows(rows)})
}

// progressBar — «[██████░░░░] 62%».
func progressBar(done, total uint64) string {
	if total == 0 {
		return ""
	}
	if done > total {
		done = total
	}
	pct := int(done * 100 / total)
	n := pct / 10
	return "[" + strings.Repeat("█", n) + strings.Repeat("░", 10-n) + "] " + fmt.Sprintf("%d%%", pct)
}

func mib(v uint64) string { return fmt.Sprintf("%.1f", float64(v)/(1<<20)) }

// progressText — экран хода (HTML).
func progressText(p ActProgress, elapsed time.Duration) string {
	var b strings.Builder
	b.WriteString(html.EscapeString(menu.Breadcrumb(menu.Storage)) + "\n\n")
	title := p.Title
	if title == "" {
		title = "Выполняю"
	}
	b.WriteString("⏳ <b>" + html.EscapeString(title) + "</b>\n")
	if p.Stage != "" {
		st := html.EscapeString(p.Stage)
		if p.Steps > 1 {
			st = fmt.Sprintf("Этап %d/%d · %s", p.Step, p.Steps, st)
		}
		b.WriteString(st + "\n")
	}
	if p.Total > 0 {
		b.WriteString(progressBar(p.Done, p.Total) + " · " + mib(p.Done) + " / " + mib(p.Total) + " MiB")
		if p.Rate > 0 {
			b.WriteString(fmt.Sprintf(" · %.1f МБ/с", p.Rate/1e6))
		}
		b.WriteString("\n")
	}
	b.WriteString(fmt.Sprintf("⏱ Прошло: %d с", int(elapsed.Seconds())))
	return b.String()
}

// progressLive — живой экран хода: последнее состояние рисуется не чаще progEvery (смена этапа — сразу,
// если прошло ≥ progStage), одинаковый текст не отправляется. stop() ждёт остановки — после неё правок нет.
type progressLive struct {
	mu      sync.Mutex
	cur     ActProgress
	changed bool
	stepKey string
	done    chan struct{}
	wg      sync.WaitGroup
}

// startProgress сразу рисует экран с заголовком (msg ≤ 0 — новым сообщением) и возвращает id окна.
// Фоновый тикер каждые progEvery перерисовывает последнее состояние с новым «Прошло», даже если
// действие надолго заблокировано без обратных вызовов (например, fsync после быстрой записи в кэш).
func (b *Bot) startProgress(ctx context.Context, chat, msg int64, title string) (*progressLive, func(ActProgress), int64) {
	pl := &progressLive{cur: ActProgress{Title: title}, done: make(chan struct{})}
	start := progClock()
	var last time.Time
	lastText := ""
	stage := "Подготовка…"
	if title == "" {
		title = "Выполняю"
	}
	pl.cur.Stage = stage
	draw := func(force bool) {
		pl.mu.Lock()
		p := pl.cur
		key := fmt.Sprintf("%d/%s", p.Step, p.Stage)
		stageChanged := key != pl.stepKey
		pl.mu.Unlock()
		since := time.Since(last)
		if !force && since < progEvery && !(stageChanged && since >= progStage) {
			return
		}
		t := progressText(p, progClock().Sub(start))
		if t == lastText {
			return
		}
		select {
		case <-pl.done: // уже остановлен — итог рисует владелец
			return
		default:
		}
		pl.mu.Lock()
		pl.stepKey = key
		pl.mu.Unlock()
		lastText, last = t, time.Now()
		if id := b.renderView(ctx, chat, msg, "sa:", view{t, true, nil}); id > 0 { // ошибки правки не важны
			msg = id
		}
	}
	draw(true)
	first := msg
	pl.wg.Add(1)
	go func() {
		defer pl.wg.Done()
		tk := time.NewTicker(progTick)
		defer tk.Stop()
		for {
			select {
			case <-pl.done:
				return
			case <-ctx.Done():
				return
			case <-tk.C:
				draw(false)
			}
		}
	}()
	return pl, func(p ActProgress) {
		pl.mu.Lock()
		if p.Title == "" {
			p.Title = pl.cur.Title
		}
		pl.cur = p
		pl.mu.Unlock()
	}, first
}

func (pl *progressLive) stop() {
	select {
	case <-pl.done:
	default:
		close(pl.done)
	}
	pl.wg.Wait()
}

// storageAct — действие act (например «um:sdb1»): живой ход в окне, затем итог над экраном возврата.
func (b *Bot) storageAct(ctx context.Context, chat, msg int64, act string) {
	if b.Hooks.StorageAct == nil || b.Hooks.StorageView == nil {
		return
	}
	if !b.isOwner(chat) {
		b.storageScreen(ctx, chat, msg, "", "🔒 Управлять накопителями может только владелец бота.")
		return
	}
	title := ""
	if b.Hooks.StorageTitle != nil {
		title = b.Hooks.StorageTitle(act)
	}
	// Контекст обработчика обновления отменяется сразу после возврата из dispatch — фоновое действие,
	// его экран хода и итог должны его пережить, иначе правки и само действие обрываются.
	bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storageActMax)
	pl, prog, id := b.startProgress(bctx, chat, msg, title) // первый экран — уже с названием действия
	if id > 0 {
		msg = id
	}
	go func() {
		ctx := bctx
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				pl.stop()
				b.storageScreen(ctx, chat, msg, "", "❌ Внутренняя ошибка действия.")
			}
		}()
		var out bytes.Buffer
		back, err := b.Hooks.StorageAct(ctx, act, &out, prog)
		pl.stop() // до итога: поздняя правка хода не затрёт результат
		note := "✅ Готово."
		if err != nil {
			note = "❌ " + textx.HTMLPaths(textx.TruncRunes(err.Error(), 400))
		}
		if log := strings.TrimSpace(out.String()); log != "" {
			r := []rune(log)
			if len(r) > storageLogMax {
				log = "…" + string(r[len(r)-storageLogMax:])
			}
			note += "\n<blockquote expandable>" + textx.HTMLPaths(log) + "</blockquote>"
		}
		b.storageScreen(ctx, chat, msg, back, note)
	}()
}
