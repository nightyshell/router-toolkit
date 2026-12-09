package remote

import (
	"time"

	"github.com/nightyshell/router-toolkit/internal/apps"
)

// OpenItem — один открытый доступ (правило на WAN или туннель), для списка кнопками «Закрыть».
type OpenItem struct {
	App     string
	Kind    string // "wan" | "tunnel"
	Detail  string // адрес/URL
	Expires time.Time
}

// AppTitle — человеческое имя приложения по id.
func AppTitle(id string) string {
	if a, ok := apps.Get(id); ok {
		return a.Name
	}
	return id
}
