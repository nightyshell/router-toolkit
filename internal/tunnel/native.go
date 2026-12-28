package tunnel

import (
	"context"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Встроенные клиенты туннелей: протоколы localtunnel и bore простые, поэтому живут прямо в rtk (горутины
// вместо отдельного процесса: ни Node.js, ни лишних ~6–39 МБ ОЗУ).

// NativeConn — запущенный встроенный туннель.
type NativeConn struct {
	URL   string
	Extra string        // что показать рядом со ссылкой
	Done  chan struct{} // закрывается, когда туннель перестал работать
	Stop  func()
}

// NativeStart запускает встроенный клиент: публикует 127.0.0.1:port и возвращает адрес. ctx живёт, пока нужен туннель.
type NativeStart func(ctx context.Context, port int) (*NativeConn, error)

func startNative(ctx context.Context, p Provider, port int, wait time.Duration) (*Session, error) {
	tctx, cancel := context.WithCancel(ctx)
	type res struct {
		c   *NativeConn
		err error
	}
	rc := make(chan res, 1)
	t0 := time.Now()
	go func() {
		defer safe.Recover("tunnel/native")
		c, err := p.Native(tctx, port)
		rc <- res{c, err}
	}()
	select {
	case r := <-rc:
		if r.err != nil {
			cancel()
			return nil, fmt.Errorf("%s: %w", p.ID, r.err)
		}
		s := &Session{Provider: p.ID, Port: port, URL: r.c.URL, Extra: r.c.Extra, Started: t0, Took: time.Since(t0),
			done: r.c.Done, Strict404: p.Strict404, Plain: p.Plain}
		var once sync.Once
		s.stopFn = func() { once.Do(func() { cancel(); r.c.Stop() }) }
		return s, nil
	case <-time.After(wait):
		cancel()
		return nil, fmt.Errorf("%s: адрес не получен за %v", p.ID, wait)
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	}
}

// dialHost соединяется с host:port нашим резолвером (системный DNS на роутере бывает кривым).
func dialHost(ctx context.Context, host string, port int) (net.Conn, error) {
	ips, err := Lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var last error
	for _, ip := range ips {
		c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
		if err == nil {
			return c, nil
		}
		if last == nil {
			last = err // самая показательная ошибка — первая (IPv4)
		}
	}
	return nil, last
}

// pipe гоняет байты в обе стороны, пока одна из сторон не закроется.
func pipe(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	cp := func(dst, src net.Conn) {
		defer wg.Done()
		io.Copy(dst, src)
		if tc, ok := dst.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
	}
	safe.Go("native", func() { cp(a, b) })
	safe.Go("native", func() { cp(b, a) })
	wg.Wait()
	a.Close()
	b.Close()
}

// health следит за тем, что хотя бы одно соединение с сервисом удавалось недавно; иначе закрывает done.
type health struct {
	last atomic.Int64
}

// Монотонное время: перевод системных часов (NTP после загрузки) не должен делать живое соединение «несвежим».
func (h *health) ok() { h.last.Store(safe.MonoNano() + 1) }
func (h *health) fresh(max time.Duration) bool {
	return time.Duration(safe.MonoNano()+1-h.last.Load()) < max
}
