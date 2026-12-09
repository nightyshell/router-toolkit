package tgbot

import (
	"context"
	"time"
)

// AppInfo — приложение для мастера «Открыть доступ».
type AppInfo struct {
	ID      string
	Name    string
	Port    int
	Running bool // порт слушается
	HTTP    bool
}

// OpenAccess — открытый доступ для мастера «Закрыть доступ».
type OpenAccess struct {
	App     string
	Title   string
	Kind    string
	Detail  string
	Expires time.Time
}

// Hooks — внешние функции, которые бот использует для мастеров и настроек.
type Hooks struct {
	Apps   func() []AppInfo
	IPKind func(ctx context.Context) (white bool, text string)
	Opens  func() []OpenAccess
	// Rename сохраняет новое имя роутера (в конфиг).
	Rename func(name string) error
}
