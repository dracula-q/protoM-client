package tunnel

import (
	"errors"
	"io"
	"net"
	"time"

	routeinfo "github.com/dracula-q/protoM/apis/routing"
)

const defaultSniffTimeout = 150 * time.Millisecond

// sniffTCPInitial reads initial client bytes from conn up to timeout/routeinfo.MaxSniffBytes
// to extract a TLS ClientHello SNI or HTTP Host header without introducing delay
// for non-TLS/non-HTTP protocols.
func sniffTCPInitial(conn net.Conn, timeout time.Duration) (host string, first []byte, readErr error) {
	if timeout <= 0 {
		timeout = defaultSniffTimeout
	}
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	defer func() {
		_ = conn.SetReadDeadline(time.Time{})
	}()

	buf := make([]byte, routeinfo.MaxSniffBytes)
	total := 0
	for total < len(buf) {
		n, err := conn.Read(buf[total:])
		if n > 0 {
			total += n
			h, needMore := routeinfo.Host(buf[:total])
			if h != "" {
				return h, buf[:total], nil
			}
			if !needMore {
				return "", buf[:total], nil
			}
		}
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return "", buf[:total], nil
			}
			if errors.Is(err, io.EOF) {
				if total > 0 {
					return "", buf[:total], nil
				}
				return "", nil, err
			}
			return "", buf[:total], err
		}
	}
	return "", buf[:total], nil
}
