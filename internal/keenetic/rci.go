// Package keenetic: клиент локального RCI API KeeneticOS (http://localhost:79/rci).
// С самого роутера RCI отвечает без авторизации (подтверждено проектами
// Ground-Zerro/keenetic-white-ip и установщиком Entware, который делает POST в /rci/).
// На клонах без NDMS (не Keenetic) модуль просто сообщает "RCI недоступен".
package keenetic

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type RCI struct {
	Base string
	hc   *http.Client
}

func New() *RCI {
	return &RCI{Base: "http://127.0.0.1:79/rci", hc: &http.Client{Timeout: 10 * time.Second}}
}

// Get: GET /rci/<path>, например "show/interface", "show/wans" (как в keenetic-white-ip).
func (r *RCI) Get(path string, v any) error {
	resp, err := r.hc.Get(r.Base + "/" + path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("rci %s: %s", path, resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(v)
}

// Post отправляет пакет команд в формате RCI JSON, например
// [{"system":{"configuration":{"save":true}}}].
func (r *RCI) Post(body any, v any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := r.hc.Post(r.Base+"/", "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if v == nil {
		io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(v)
}

// Available — есть ли NDMS на этом устройстве.
func (r *RCI) Available() bool {
	var m map[string]any
	return r.Get("show/version", &m) == nil
}

// Iface — минимальный набор полей из show/interface (имена полей проверить на устройстве).
type Iface struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Descr      string `json:"description"`
	Address    string `json:"address"`
	State      string `json:"state"`
	Link       string `json:"link"`
	Connected  string `json:"connected"`
	SystemName string `json:"-"`
	Global     bool   `json:"global"`
	Priority   int    `json:"priority"`
}

// Interfaces возвращает интерфейсы NDMS (show/interface отдаёт map id->объект).
func (r *RCI) Interfaces() (map[string]Iface, error) {
	m := map[string]Iface{}
	err := r.Get("show/interface", &m)
	return m, err
}

// SystemName: имя Linux-интерфейса по id NDMS (show/interface/system-name?name=Wireguard0 -> "nwg0").
func (r *RCI) SystemName(id string) (string, error) {
	var s string
	err := r.Get("show/interface/system-name?name="+id, &s)
	return s, err
}
