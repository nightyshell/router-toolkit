package tunnel

import "fmt"

// Резервный Cloudflare (cloudflared) по умолчанию выключен: процесс занимает ~35 МБ RSS, бинарник ~25 МБ.
// Предлагается только когда остальные туннели не поднялись и роутер его потянет.
const (
	CFMinTotalMB = 384 // «RAM 512MB+»: роутер на 512 МБ показывает в MemTotal ~430–490 МБ
	CFMinAvailMB = 100 // свободно (MemAvailable) сейчас
	CFNeedMB     = 30  // место под бинарник (~24.5 МБ) с запасом
)

// CFEnv — то, что известно о роутере для решения про cloudflared.
type CFEnv struct {
	TotalMB, AvailMB uint64
	OptFreeMB        uint64 // свободно во встроенной памяти (/opt)
	USB              string // раздел USB для приложений ("" — нет)
	USBFreeMB        uint64
	Installed        bool
}

// CFPlace — куда ставить cloudflared: на USB (предпочтительно), в /opt, или некуда.
func CFPlace(e CFEnv) (usb bool, ok bool) {
	if e.USB != "" && e.USBFreeMB >= CFNeedMB {
		return true, true
	}
	if e.OptFreeMB >= CFNeedMB {
		return false, true
	}
	return false, false
}

// CFEligible — потянет ли роутер cloudflared (память + место, если ещё не установлен). Пустая причина — да.
func CFEligible(e CFEnv) string {
	if e.TotalMB < CFMinTotalMB {
		return fmt.Sprintf("мало памяти: всего %d МБ, нужно от %d МБ", e.TotalMB, CFMinTotalMB)
	}
	if e.AvailMB < CFMinAvailMB {
		return fmt.Sprintf("мало свободной памяти: %d МБ, нужно от %d МБ", e.AvailMB, CFMinAvailMB)
	}
	if !e.Installed {
		if _, ok := CFPlace(e); !ok {
			return fmt.Sprintf("мало места: нужно ~%d МБ на USB или во встроенной памяти", CFNeedMB)
		}
	}
	return ""
}

// CanOfferCloudflared — предлагать ли включить резервный Cloudflare: только если ни один другой туннель
// не поднялся и роутер его потянет. Вторая величина — почему нет (для пояснения; "" если не нужно).
func CanOfferCloudflared(othersUp bool, e CFEnv) (bool, string) {
	if othersUp {
		return false, ""
	}
	if why := CFEligible(e); why != "" {
		return false, why
	}
	return true, ""
}
