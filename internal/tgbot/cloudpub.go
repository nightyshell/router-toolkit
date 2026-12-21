package tgbot

import (
	"bytes"
	"context"
	"strings"
)

// Подключение CloudPub из раздела «🔓 Удалённый доступ»: ссылка на регистрацию, где взять токен,
// бот ждёт токен (или «email пароль»), сразу удаляет сообщение с секретом, проверяет и сохраняет.

const (
	cpSignUp    = "https://cloudpub.ru/auth/sign-up"
	cpDashboard = "https://cloudpub.ru/dashboard"
	cpBack      = "rs:" // назад — в «⚙️ Настройка доступа»
)

// cloudpubRow — кнопка в разделе «🔓 Удалённый доступ».
func (b *Bot) cloudpubRow() []button {
	if b.Hooks.CloudPub == nil {
		return nil
	}
	if on, _ := b.Hooks.CloudPub(); on {
		return []button{{Text: "🇷🇺 CloudPub: подключён", Data: "w:cp:"}}
	}
	return []button{{Text: "🇷🇺 Подключить CloudPub (работает из России)", Data: "w:cp:"}}
}

const cpHowTo = "🇷🇺 CloudPub — туннель с серверами в России: ссылки открываются с телефона в РФ без VPN " +
	"(зарубежные бесплатные туннели из России обычно не открываются). Бесплатно, 250 ГБ в месяц.\n\n" +
	"1. Зарегистрируйтесь на cloudpub.ru (кнопка ниже) и подтвердите почту/телефон.\n" +
	"2. Войдите в личный кабинет — токен на главной странице, скопируйте его.\n" +
	"3. Пришлите токен сюда одним сообщением.\n" +
	"   Можно вместо токена прислать «email пароль» через пробел.\n\n" +
	"Сообщение с токеном я сразу удалю из чата; токен хранится только на роутере."

func (b *Bot) cloudpubStep(ctx context.Context, chat, msg int64, step string) {
	h := b.Hooks
	if h.CloudPub == nil || h.CloudPubConnect == nil {
		b.show(ctx, chat, msg, "Недоступно.", [][]button{menuBack("🔓 Удалённый доступ")})
		return
	}
	on, info := h.CloudPub()
	switch step {
	case "cp": // экран CloudPub
		if !on {
			b.cloudpubAsk(ctx, chat, msg, cpHowTo)
			return
		}
		b.show(ctx, chat, msg, "🇷🇺 CloudPub подключён ("+info+").\n\n"+
			"При «Открыть доступ» ссылка CloudPub идёт первой — её и открывайте из России.",
			[][]button{
				{{Text: "🔁 Заменить токен", Data: "w:cpr:"}},
				{{Text: "🗑 Отключить CloudPub", Data: "w:cpd:"}},
				{{Text: "🌐 Личный кабинет", Data: "url:" + cpDashboard}},
				{{Text: "◀ Назад", Data: cpBack}, {Text: "⬅️ Меню", Data: "home:"}},
			})
	case "cpr": // заменить токен
		b.cloudpubAsk(ctx, chat, msg, "🔁 Пришлите новый токен CloudPub (или «email пароль»). Текущий останется, если новый не подойдёт.")
	case "cpd": // отключить: подтверждение
		b.show(ctx, chat, msg, "Отключить CloudPub? Токен будет удалён с роутера, ссылки CloudPub перестанут работать.",
			[][]button{{{Text: "🗑 Да, отключить", Data: "w:cpy:"}}, {{Text: "✖️ Отмена", Data: "w:cp:"}}})
	case "cpy":
		if h.CloudPubOff != nil {
			if err := h.CloudPubOff(); err != nil {
				b.show(ctx, chat, msg, "Не получилось отключить: "+err.Error(), [][]button{menuBack("🔓 Удалённый доступ")})
				return
			}
		}
		b.show(ctx, chat, msg, "CloudPub отключён.", [][]button{
			{{Text: "🇷🇺 Подключить снова", Data: "w:cp:"}}, menuBack("🔓 Удалённый доступ")})
	}
}

// cloudpubAsk — инструкция и ожидание токена.
func (b *Bot) cloudpubAsk(ctx context.Context, chat, msg int64, text string) {
	st := b.state(chat)
	b.mu.Lock()
	st.await = "cpk:"
	b.mu.Unlock()
	b.show(ctx, chat, msg, text, [][]button{
		{{Text: "📝 Регистрация на cloudpub.ru", Data: "url:" + cpSignUp}},
		{{Text: "🔑 Личный кабинет (там токен)", Data: "url:" + cpDashboard}},
		{{Text: "✖️ Отмена", Data: cpBack}},
	})
}

// cloudpubSecret — пришёл токен: сообщение уже удалено, проверяем и сохраняем.
func (b *Bot) cloudpubSecret(ctx context.Context, chat, msg int64, secret string) {
	secret = strings.TrimSpace(secret)
	b.async(ctx, chat, msg, "⏳ Проверяю токен CloudPub… (при первом подключении скачиваю клиент, ~3 МБ)",
		func(ctx context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
			info, err := b.Hooks.CloudPubConnect(ctx, secret)
			if err != nil {
				st := b.state(chat)
				b.mu.Lock()
				st.await = "cpk:" // можно сразу прислать ещё раз
				b.mu.Unlock()
				return "❌ " + err.Error() + "\n\nПришлите токен ещё раз (сообщение я удалю).", [][]button{
					{{Text: "🔑 Личный кабинет (там токен)", Data: "url:" + cpDashboard}},
					{{Text: "✖️ Отмена", Data: cpBack}},
				}, false, nil
			}
			return "✅ CloudPub подключён (" + info + ").\n\nТеперь «🔓 Открыть доступ» первой выдаёт ссылку 🇷🇺 CloudPub — она открывается из России без VPN.",
				[][]button{{{Text: "🔓 Открыть доступ", Data: "c:remote_open"}}, menuBack("🔓 Удалённый доступ")}, false, nil
		})
}
