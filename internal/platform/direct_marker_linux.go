//go:build linux && !android

package platform

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// The helper owns CAP_NET_ADMIN. The client sends an unconnected socket
// through a private, per-TUN socketpair before Dial or Listen binds it.
// No PID lookup, public IPC method or privileged client is required.
const linuxDirectMark = 0x504d4449

func markerConn(fd int) (*net.UnixConn, error) {
	f := os.NewFile(uintptr(fd), "protom-split")
	defer f.Close()
	c, err := net.FileConn(f)
	if err != nil {
		return nil, err
	}
	uc, ok := c.(*net.UnixConn)
	if !ok {
		c.Close()
		return nil, errors.New("platform: invalid split socket channel")
	}
	return uc, nil
}

func StartDirectMarker() (int, func(), error) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, nil, err
	}
	srv, err := markerConn(pair[0])
	if err != nil {
		unix.Close(pair[1])
		return -1, nil, err
	}
	go func() {
		defer srv.Close()
		oob := make([]byte, unix.CmsgSpace(4))
		var msg [1]byte
		for {
			n, nn, flags, _, err := srv.ReadMsgUnix(msg[:], oob)
			if err != nil {
				return
			}
			ok := markReceivedSocket(oob[:nn], flags)
			if n != 1 || !ok {
				return
			}
			if _, err = srv.Write([]byte{1}); err != nil {
				return
			}
		}
	}()
	return pair[1], func() { _ = srv.Close() }, nil
}

func markReceivedSocket(oob []byte, flags int) bool {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return false
	}
	var fds []int
	for i := range msgs {
		rights, _ := unix.ParseUnixRights(&msgs[i])
		fds = append(fds, rights...)
	}
	defer func() {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
	}()
	if len(fds) != 1 || flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 {
		return false
	}
	fd := fds[0]
	family, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DOMAIN)
	if err != nil || (family != unix.AF_INET && family != unix.AF_INET6) {
		return false
	}
	proto, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PROTOCOL)
	if err != nil || (proto != unix.IPPROTO_TCP && proto != unix.IPPROTO_UDP) {
		return false
	}
	typ, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || (typ != unix.SOCK_STREAM && typ != unix.SOCK_DGRAM) {
		return false
	}
	if _, err := unix.Getpeername(fd); err != unix.ENOTCONN {
		return false
	}
	return unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_MARK, linuxDirectMark) == nil
}

type directMarker struct {
	*net.UnixConn
	mu sync.Mutex
}

func OpenDirectMarker(fd int) (DirectSocketMarker, error) {
	c, err := markerConn(fd)
	if err != nil {
		return nil, err
	}
	return &directMarker{UnixConn: c}, nil
}

func (m *directMarker) Mark(fd int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if _, _, err := m.WriteMsgUnix([]byte{1}, unix.UnixRights(fd), nil); err != nil {
		_ = m.Close()
		return fmt.Errorf("send split socket to helper: %w", err)
	}
	var ack [1]byte
	if n, err := m.Read(ack[:]); err != nil || n != 1 || ack[0] != 1 {
		_ = m.Close()
		return errors.New("platform: helper did not mark split socket")
	}
	return nil
}
