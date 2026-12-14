package safe

import (
	"testing"
	"time"
)

func TestRunRecovers(t *testing.T) {
	if err := Run("t", func() { var m map[string]int; m["a"] = 1 }); err == nil {
		t.Fatal("ожидалась ошибка")
	}
	if err := Run("t", func() {}); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool)
	Go("t", func() { defer close(done); panic("x") })
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("горутина не завершилась")
	}
	Progress()
	if SinceProgress() > time.Second {
		t.Fatal("progress")
	}
}
