package keenetic

import (
	"encoding/json"
	"strconv"
	"strings"
)

// YesNo — поле Keenetic, которое в RCI бывает и булевым, и строкой "yes"/"no"
// (в CLI — yes/no; в JSON форума и сторонних клиентов — обычно true/false).
type YesNo bool

func (y *YesNo) UnmarshalJSON(b []byte) error {
	b = bytesTrim(b)
	s := strings.Trim(string(b), `"`)
	switch strings.ToLower(s) {
	case "true", "yes", "1":
		*y = true
	case "false", "no", "0", "null", "":
		*y = false
	default:
		if v, err := strconv.ParseBool(s); err == nil {
			*y = YesNo(v)
		}
	}
	return nil
}

func (y YesNo) Bool() bool { return bool(y) }

func bytesTrim(b []byte) []byte {
	i, j := 0, len(b)
	for i < j && (b[i] == ' ' || b[i] == '\n' || b[i] == '\t' || b[i] == '\r') {
		i++
	}
	for j > i && (b[j-1] == ' ' || b[j-1] == '\n' || b[j-1] == '\t' || b[j-1] == '\r') {
		j--
	}
	return b[i:j]
}

func jsonString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return ""
	}
}

func jsonYes(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		s := strings.ToLower(t)
		return s == "yes" || s == "true" || s == "1"
	}
	return false
}
