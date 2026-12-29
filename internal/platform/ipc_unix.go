//go:build linux && !android

package platform

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// SupportsIPCFDPassing reports whether local IPC supports passing OS file
// descriptors out-of-band (Unix SCM_RIGHTS).
func SupportsIPCFDPassing() bool { return true }

func closeIPCFD(fd int) {
	if fd >= 0 {
		_ = unix.Close(fd)
	}
}

// DefaultIPCEndpoint returns a user-private Unix domain socket path inside
// XDG_RUNTIME_DIR, /run/protom (for root when XDG_RUNTIME_DIR is unset), or a
// symlink-checked, owner-verified 0700 per-UID fallback directory in /tmp.
func DefaultIPCEndpoint(name string) (string, error) {
	return defaultIPCEndpointWith(name, defaultUnixIPCPathEnv())
}

func defaultIPCEndpointWith(name string, env unixIPCPathEnv) (string, error) {
	safe := sanitizeIPCName(name)
	uid := env.euid
	if env.xdgRuntime != "" {
		dir := filepath.Join(env.xdgRuntime, "protom")
		if err := ensureSafeHelperSocketDir(dir, uid, env); err == nil {
			return filepath.Join(dir, safe+".sock"), nil
		}
	}
	if uid == 0 && env.runBase != "" && isRealDirOwnedByEnv(env.runBase, 0, env) {
		rootDir := filepath.Join(env.runBase, "protom")
		if err := ensureSafeHelperSocketDir(rootDir, 0, env); err == nil {
			return filepath.Join(rootDir, safe+".sock"), nil
		} else if !errors.Is(err, os.ErrPermission) && !errors.Is(err, syscall.EROFS) {
			return "", err
		}
	}
	dir := filepath.Join(env.tmpDir, fmt.Sprintf("protom-%d", uid))
	if err := ensureSafeHelperSocketDir(dir, uid, env); err != nil {
		return "", err
	}
	return filepath.Join(dir, safe+".sock"), nil
}

type unixIPCPathEnv struct {
	runBase     string
	runUserBase string
	tmpDir      string
	xdgRuntime  string
	euid        int
	chown       func(path string, uid, gid int) error
	statUID     func(fi os.FileInfo) (int, bool)
}

func defaultUnixIPCPathEnv() unixIPCPathEnv {
	return unixIPCPathEnv{
		runBase:     "/run",
		runUserBase: "/run/user",
		tmpDir:      os.TempDir(),
		xdgRuntime:  strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")),
		euid:        os.Geteuid(),
	}
}

func fileOwnerUID(fi os.FileInfo, env unixIPCPathEnv) (int, bool) {
	if env.statUID != nil {
		return env.statUID(fi)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

func isRealDirOwnedBy(path string, expectedUID int) bool {
	return isRealDirOwnedByEnv(path, expectedUID, unixIPCPathEnv{})
}

func isRealDirOwnedByEnv(path string, expectedUID int, env unixIPCPathEnv) bool {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return false
	}
	ownerUID, ok := fileOwnerUID(fi, env)
	if !ok {
		return false
	}
	return ownerUID == expectedUID
}

func openDirNoFollow(dir string) (int, unix.Stat_t, error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
			return -1, unix.Stat_t{}, fmt.Errorf("platform: refusing unsafe IPC directory %s (symlink or non-directory)", dir)
		}
		return -1, unix.Stat_t{}, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return -1, unix.Stat_t{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		_ = unix.Close(fd)
		return -1, unix.Stat_t{}, fmt.Errorf("platform: refusing unsafe IPC directory %s (symlink or non-directory)", dir)
	}
	return fd, st, nil
}

func ensureSafeHelperSocketDir(dir string, targetUID int, env unixIPCPathEnv) error {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if merr := os.Mkdir(dir, 0o700); merr != nil && !errors.Is(merr, os.ErrExist) {
			if merr := os.MkdirAll(dir, 0o700); merr != nil {
				return merr
			}
		}
	} else if err != nil {
		return err
	}

	fd, st, err := openDirNoFollow(dir)
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	ownerUID := int(st.Uid)
	if env.statUID != nil {
		if fi, lerr := os.Lstat(dir); lerr == nil {
			if u, ok := env.statUID(fi); ok {
				ownerUID = u
			}
		}
	}
	if ownerUID != targetUID && ownerUID != 0 {
		return fmt.Errorf("platform: refusing IPC directory %s owned by unexpected uid %d", dir, ownerUID)
	}
	if err := unix.Fchmod(fd, 0o700); err != nil {
		return err
	}
	if env.euid == 0 && targetUID > 0 {
		if env.chown != nil {
			if err := env.chown(dir, targetUID, -1); err != nil {
				return err
			}
		} else if err := unix.Fchown(fd, targetUID, -1); err != nil {
			return err
		}
		if err := unix.Fchmod(fd, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// DefaultHelperIPCEndpointForUID returns the canonical Unix domain socket path
// for the privileged TUN helper serving the given target user UID.
//
// For uid == 0 (root-only helper), /run/protom/helper.sock (0700 root:root) is
// preferred whenever /run is a real root-owned writable directory, avoiding
// world-writable /tmp local DoS. Otherwise, when /run/user/<uid> exists as a
// real directory owned by uid, the socket lives at
// /run/user/<uid>/protom/helper.sock; failing that it falls back to
// /tmp/protom-<uid>/helper.sock. This ensures a helper started via
// `sudo protom-desktop helper --allow-uid <uid>` (where XDG_RUNTIME_DIR is
// stripped) and the unprivileged GUI process (running as <uid>) agree on the
// exact same socket path and permissions.
func DefaultHelperIPCEndpointForUID(uid int) (string, error) {
	return defaultHelperIPCEndpointForUIDWith(uid, defaultUnixIPCPathEnv())
}

func defaultHelperIPCEndpointForUIDWith(uid int, env unixIPCPathEnv) (string, error) {
	if uid < 0 {
		uid = env.euid
	}
	if uid == 0 && env.runBase != "" && isRealDirOwnedByEnv(env.runBase, 0, env) {
		rootDir := filepath.Join(env.runBase, "protom")
		if err := ensureSafeHelperSocketDir(rootDir, 0, env); err == nil {
			return filepath.Join(rootDir, "helper.sock"), nil
		} else if !errors.Is(err, os.ErrPermission) && !errors.Is(err, syscall.EROFS) {
			return "", err
		}
	}

	runUserDir := filepath.Join(env.runUserBase, strconv.Itoa(uid))
	if isRealDirOwnedByEnv(runUserDir, uid, env) {
		dir := filepath.Join(runUserDir, "protom")
		if err := ensureSafeHelperSocketDir(dir, uid, env); err != nil {
			return "", err
		}
		return filepath.Join(dir, "helper.sock"), nil
	}

	fallbackDir := filepath.Join(env.tmpDir, fmt.Sprintf("protom-%d", uid))
	if err := ensureSafeHelperSocketDir(fallbackDir, uid, env); err != nil {
		return "", err
	}
	return filepath.Join(fallbackDir, "helper.sock"), nil
}

// HelperIPCEndpointCandidates returns the ordered list of candidate helper IPC
// socket paths for uid without creating or modifying directories.
func HelperIPCEndpointCandidates(uid int) []string {
	return helperIPCEndpointCandidatesWith(uid, defaultUnixIPCPathEnv())
}

func helperIPCEndpointCandidatesWith(uid int, env unixIPCPathEnv) []string {
	if uid < 0 {
		uid = env.euid
	}
	var out []string
	seen := make(map[string]bool, 4)
	add := func(p string) {
		p = filepath.Clean(p)
		if p == "" || p == "." || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}

	if uid == 0 && env.runBase != "" {
		add(filepath.Join(env.runBase, "protom", "helper.sock"))
	}
	if uid > 0 && env.runBase != "" {
		add(filepath.Join(env.runBase, "protom", fmt.Sprintf("helper-%d.sock", uid)))
	}

	runUserDir := filepath.Join(env.runUserBase, strconv.Itoa(uid))
	runUserSock := filepath.Join(runUserDir, "protom", "helper.sock")
	tmpSock := filepath.Join(env.tmpDir, fmt.Sprintf("protom-%d", uid), "helper.sock")
	hasRunUser := isRealDirOwnedByEnv(runUserDir, uid, env)

	if hasRunUser {
		add(runUserSock)
		if uid == env.euid && env.xdgRuntime != "" {
			add(filepath.Join(env.xdgRuntime, "protom", "helper.sock"))
		}
		add(tmpSock)
	} else {
		add(tmpSock)
		if uid == env.euid && env.xdgRuntime != "" {
			add(filepath.Join(env.xdgRuntime, "protom", "helper.sock"))
		}
		add(runUserSock)
	}
	return out
}

// isSharedMultiUserHelperDir reports whether dir is the shared runtime
// directory that holds per-UID helper sockets (.../run/protom). That directory
// must stay root-owned and traversable; handing it to one user would lock out
// every other local account.
func isSharedMultiUserHelperDir(dir string) bool {
	clean := filepath.Clean(dir)
	return filepath.Base(clean) == "protom" && filepath.Base(filepath.Dir(clean)) == "run"
}

func keepSharedMultiUserHelperDir(dir string, myUID uint32) error {
	fd, st, err := openDirNoFollow(dir)
	if err != nil {
		return fmt.Errorf("platform: refusing unsafe IPC parent directory %s (symlink or non-directory): %w", dir, err)
	}
	defer unix.Close(fd)
	if myUID != 0 {
		return nil
	}
	// Reclaim a directory left owned by a single user, then keep it root:root
	// 0755 so other UIDs can still reach helper-<uid>.sock. Never chown it to
	// the allowed desktop user.
	if os.Geteuid() == 0 && st.Uid != 0 {
		if err := unix.Fchown(fd, 0, 0); err != nil {
			return err
		}
	}
	if err := unix.Fchmod(fd, 0o755); err != nil {
		return err
	}
	return nil
}

func ensureAllowedSocketParentDir(dir string, allowedUID int, myUID uint32, chown func(path string, uid, gid int) error) error {
	if allowedUID <= 0 {
		return nil
	}
	if isSharedMultiUserHelperDir(dir) {
		return keepSharedMultiUserHelperDir(dir, myUID)
	}
	if myUID != 0 {
		return nil
	}
	base := filepath.Base(dir)
	if base != "protom" && base != fmt.Sprintf("protom-%d", allowedUID) {
		return nil
	}
	fd, st, err := openDirNoFollow(dir)
	if err != nil {
		return fmt.Errorf("platform: refusing unsafe IPC parent directory %s (symlink or non-directory): %w", dir, err)
	}
	defer unix.Close(fd)

	// Only chown directories owned by root (never touch directories owned by
	// arbitrary other users), operating strictly on the O_NOFOLLOW FD.
	if st.Uid == 0 {
		if err := unix.Fchmod(fd, 0o700); err != nil {
			return err
		}
		if chown != nil {
			if err := chown(dir, allowedUID, -1); err != nil {
				return err
			}
		} else if err := unix.Fchown(fd, allowedUID, -1); err != nil {
			return err
		}
		if err := unix.Fchmod(fd, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func chmodSocketNoFollow(dirFD int, base string, wantDev uint64, wantIno uint64, mode uint32) error {
	// Prefer kernel AT_SYMLINK_NOFOLLOW fchmodat (Linux 6.6+ / BSDs).
	if err := unix.Fchmodat(dirFD, base, mode, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		return nil
	} else if !errors.Is(err, syscall.EOPNOTSUPP) && !errors.Is(err, syscall.ENOSYS) && !errors.Is(err, syscall.EINVAL) {
		return err
	}
	// Fallback on older Linux kernels: pin the socket entry via O_PATH|O_NOFOLLOW,
	// verify it is still the exact same socket inode, then chmod via fchmodat.
	var st unix.Stat_t
	if err := unix.Fstatat(dirFD, base, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || uint64(st.Dev) != wantDev || uint64(st.Ino) != wantIno {
		return fmt.Errorf("platform: refusing to chmod modified IPC socket %s", base)
	}
	return unix.Fchmodat(dirFD, base, mode, 0)
}

type unixIPCListener struct {
	ln          *net.UnixListener
	path        string
	expectedUID uint32
	extraUID    *uint32
}

// InstalledHelperSocketPath returns the systemd/on-demand helper socket for uid.
func InstalledHelperSocketPath(uid int) string {
	if uid <= 0 {
		return ""
	}
	return filepath.Join("/run/protom", fmt.Sprintf("helper-%d.sock", uid))
}

func listenIPC(endpoint string) (ipcListener, error) {
	return listenIPCWithOptions(endpoint, IPCServerOptions{})
}

const systemdListenFDStart = 3

// SystemdListenFDs reports how many sockets systemd passed to this process.
// It implements the sd_listen_fds protocol without linking libsystemd.
func SystemdListenFDs() (int, error) {
	pidStr := strings.TrimSpace(os.Getenv("LISTEN_PID"))
	fdsStr := strings.TrimSpace(os.Getenv("LISTEN_FDS"))
	if pidStr == "" || fdsStr == "" {
		return 0, nil
	}
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid != os.Getpid() {
		return 0, nil
	}
	if pidfd := strings.TrimSpace(os.Getenv("LISTEN_PIDFDID")); pidfd != "" {
		// Optional systemd 259+ check: ignore mismatch rather than adopting foreign FDs.
		if id, ierr := strconv.ParseUint(pidfd, 10, 64); ierr == nil {
			if self, serr := selfPIDFDID(); serr == nil && self != 0 && self != id {
				return 0, nil
			}
		}
	}
	n, err := strconv.Atoi(fdsStr)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("platform: invalid LISTEN_FDS %q", fdsStr)
	}
	for i := 0; i < n; i++ {
		fd := systemdListenFDStart + i
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			return 0, fmt.Errorf("platform: systemd fd %d: %w", fd, err)
		}
	}
	return n, nil
}

func selfPIDFDID() (uint64, error) {
	fd, err := unix.PidfdOpen(os.Getpid(), 0)
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, err
	}
	return st.Ino, nil
}

// UnsetSystemdListenEnv removes socket-activation environment so children do not
// inherit stale LISTEN_* values.
func UnsetSystemdListenEnv() {
	_ = os.Unsetenv("LISTEN_PID")
	_ = os.Unsetenv("LISTEN_PIDFDID")
	_ = os.Unsetenv("LISTEN_FDS")
	_ = os.Unsetenv("LISTEN_FDNAMES")
}

func unixSocketPathFromFD(fd int) (string, error) {
	sa, err := unix.Getsockname(fd)
	if err != nil {
		return "", err
	}
	u, ok := sa.(*unix.SockaddrUnix)
	if !ok {
		return "", errors.New("platform: inherited socket is not a Unix socket")
	}
	name := u.Name
	if i := strings.IndexByte(name, 0); i >= 0 {
		name = name[:i]
	}
	return name, nil
}

func verifyInheritedUnixSocketPath(fd int, endpoint string) error {
	got, err := unixSocketPathFromFD(fd)
	if err != nil {
		return fmt.Errorf("platform: inherited socket address: %w", err)
	}
	if filepath.Clean(got) != filepath.Clean(endpoint) {
		return fmt.Errorf("platform: inherited socket path %q does not match expected endpoint %q", got, endpoint)
	}
	return nil
}

func listenInheritedIPC(endpoint string, opts IPCServerOptions) (ipcListener, error) {
	n, err := SystemdListenFDs()
	if err != nil {
		return nil, err
	}
	if n < 1 {
		return nil, errors.New("platform: no systemd listening socket inherited")
	}
	fd := systemdListenFDStart
	sockType, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil {
		return nil, fmt.Errorf("platform: inherited fd %d is not a socket: %w", fd, err)
	}
	if sockType != unix.SOCK_STREAM {
		return nil, fmt.Errorf("platform: inherited fd %d is not a stream socket", fd)
	}
	if err := verifyInheritedUnixSocketPath(fd, endpoint); err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "systemd-helper-socket")
	if file == nil {
		return nil, errors.New("platform: inherited systemd socket fd is invalid")
	}
	lnAny, err := net.FileListener(file)
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("platform: adopt systemd socket: %w", err)
	}
	ln, ok := lnAny.(*net.UnixListener)
	if !ok {
		_ = lnAny.Close()
		return nil, errors.New("platform: inherited systemd socket is not a Unix listener")
	}
	ln.SetUnlinkOnClose(false)

	myUID := uint32(os.Geteuid())
	var extraUID *uint32
	if opts.AllowedUID != nil && *opts.AllowedUID >= 0 {
		u := uint32(*opts.AllowedUID)
		extraUID = &u
	}
	return &unixIPCListener{
		ln:          ln,
		path:        endpoint,
		expectedUID: myUID,
		extraUID:    extraUID,
	}, nil
}

func listenIPCWithOptions(endpoint string, opts IPCServerOptions) (ipcListener, error) {
	dir := filepath.Dir(endpoint)
	if fi, err := os.Lstat(dir); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return nil, fmt.Errorf("platform: IPC parent path %s is a symlink or not a directory", dir)
		}
	}
	dirMode := os.FileMode(0o700)
	if isSharedMultiUserHelperDir(dir) {
		dirMode = 0o755
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, err
	}
	myUID := uint32(os.Geteuid())
	if opts.AllowedUID != nil && *opts.AllowedUID > 0 {
		if err := ensureAllowedSocketParentDir(dir, *opts.AllowedUID, myUID, nil); err != nil {
			return nil, err
		}
	}
	dirFD, _, err := openDirNoFollow(dir)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dirFD)

	base := filepath.Base(endpoint)
	// If a stale socket file exists, probe whether a live listener owns it.
	var staleSt unix.Stat_t
	if err := unix.Fstatat(dirFD, base, &staleSt, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		if staleSt.Mode&unix.S_IFMT != unix.S_IFSOCK {
			return nil, fmt.Errorf("platform: IPC path %s exists and is not a socket", endpoint)
		}
		probe, derr := net.DialTimeout("unix", endpoint, 250*time.Millisecond)
		if derr == nil {
			_ = probe.Close()
			return nil, fmt.Errorf("platform: IPC socket %s is already in use", endpoint)
		}
		if rerr := unix.Unlinkat(dirFD, base, 0); rerr != nil && !errors.Is(rerr, syscall.ENOENT) {
			return nil, rerr
		}
	}

	addr := &net.UnixAddr{Name: endpoint, Net: "unix"}
	ln, err := net.ListenUnix("unix", addr)
	if err != nil {
		return nil, err
	}
	ln.SetUnlinkOnClose(true)

	var sockSt unix.Stat_t
	if err := unix.Fstatat(dirFD, base, &sockSt, unix.AT_SYMLINK_NOFOLLOW); err != nil || sockSt.Mode&unix.S_IFMT != unix.S_IFSOCK {
		_ = ln.Close()
		return nil, fmt.Errorf("platform: IPC socket %s was replaced during bind", endpoint)
	}
	if err := chmodSocketNoFollow(dirFD, base, uint64(sockSt.Dev), uint64(sockSt.Ino), 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	var extraUID *uint32
	if opts.AllowedUID != nil && *opts.AllowedUID >= 0 {
		u := uint32(*opts.AllowedUID)
		extraUID = &u
		if myUID == 0 && u != 0 {
			// AT_SYMLINK_NOFOLLOW guarantees root can never be tricked into
			// chowning a symlink target if the socket is swapped concurrently.
			if err := unix.Fchownat(dirFD, base, int(u), -1, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				_ = ln.Close()
				return nil, err
			}
			var verifySt unix.Stat_t
			if err := unix.Fstatat(dirFD, base, &verifySt, unix.AT_SYMLINK_NOFOLLOW); err != nil ||
				verifySt.Mode&unix.S_IFMT != unix.S_IFSOCK ||
				verifySt.Dev != sockSt.Dev || verifySt.Ino != sockSt.Ino {
				_ = ln.Close()
				return nil, fmt.Errorf("platform: IPC socket %s was replaced during ownership update", endpoint)
			}
			if err := chmodSocketNoFollow(dirFD, base, uint64(sockSt.Dev), uint64(sockSt.Ino), 0o600); err != nil {
				_ = ln.Close()
				return nil, err
			}
		}
	}
	return &unixIPCListener{
		ln:          ln,
		path:        endpoint,
		expectedUID: myUID,
		extraUID:    extraUID,
	}, nil
}

func (l *unixIPCListener) Addr() string { return l.path }

func (l *unixIPCListener) Close() error { return l.ln.Close() }

func (l *unixIPCListener) AcceptPeer() (ipcAccepted, error) {
	conn, err := l.ln.AcceptUnix()
	if err != nil {
		return ipcAccepted{}, err
	}
	cred, err := peerCredentials(conn)
	if err != nil {
		_ = conn.Close()
		return ipcAccepted{}, fmt.Errorf("%w: %v", ErrIPCUnauthorized, err)
	}
	allowed := cred.Uid == l.expectedUID || (l.extraUID != nil && cred.Uid == *l.extraUID)
	if !allowed {
		_ = conn.Close()
		return ipcAccepted{}, fmt.Errorf("%w: peer uid %d does not match process uid %d", ErrIPCUnauthorized, cred.Uid, l.expectedUID)
	}
	return ipcAccepted{
		conn: conn,
		peer: IPCPeer{PID: int(cred.Pid), UID: int(cred.Uid)},
	}, nil
}

func dialIPC(ctx context.Context, endpoint string) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", endpoint)
	if err != nil {
		return nil, err
	}
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("platform: dial did not return a Unix domain connection")
	}
	cred, err := peerCredentials(uc)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrIPCUnauthorized, err)
	}
	myUID := uint32(os.Geteuid())
	// Allow connecting to either our own user process or a root-owned helper.
	if cred.Uid != myUID && cred.Uid != 0 {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: server uid %d does not match caller uid %d", ErrIPCUnauthorized, cred.Uid, myUID)
	}
	return uc, nil
}

func peerCredentials(conn *net.UnixConn) (*unix.Ucred, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *unix.Ucred
	var sockErr error
	if cerr := raw.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); cerr != nil {
		return nil, cerr
	}
	if sockErr != nil {
		return nil, sockErr
	}
	return cred, nil
}

func writeJSONLineWithFDs(conn net.Conn, v any, fds []int) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return ErrUnsupported
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	oob := unix.UnixRights(fds...)
	n, _, err := uc.WriteMsgUnix(raw, oob, nil)
	if err != nil {
		return err
	}
	for n < len(raw) {
		m, werr := uc.Write(raw[n:])
		if werr != nil {
			return werr
		}
		n += m
	}
	return nil
}

func readLineBoundedWithFDs(conn net.Conn, limit int) ([]byte, []int, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		line, err := readLineBounded(bufio.NewReaderSize(conn, 4096), limit)
		return line, nil, err
	}

	var recvFDs []int
	closeRecv := func() {
		for _, f := range recvFDs {
			_ = unix.Close(f)
		}
		recvFDs = nil
	}

	var buf []byte
	chunk := make([]byte, 4096)
	oob := make([]byte, unix.CmsgSpace((ipcMaxPassFDs+2)*4))

	for {
		n, oobn, flags, _, err := uc.ReadMsgUnix(chunk, oob)
		if oobn > 0 {
			msgs, perr := unix.ParseSocketControlMessage(oob[:oobn])
			if perr != nil {
				closeRecv()
				return nil, nil, fmt.Errorf("platform: parse IPC SCM_RIGHTS: %w", perr)
			}
			for _, msg := range msgs {
				fds, rerr := unix.ParseUnixRights(&msg)
				if rerr != nil {
					continue
				}
				for _, f := range fds {
					unix.CloseOnExec(f)
					if len(recvFDs) >= ipcMaxPassFDs {
						_ = unix.Close(f)
						closeRecv()
						return nil, nil, errors.New("platform: too many FDs in IPC response")
					}
					recvFDs = append(recvFDs, f)
				}
			}
		}
		if flags&unix.MSG_CTRUNC != 0 {
			closeRecv()
			return nil, nil, errors.New("platform: IPC ancillary control message truncated")
		}
		if n > 0 {
			if len(buf)+n > limit {
				closeRecv()
				return nil, nil, ErrIPCMessageTooBig
			}
			buf = append(buf, chunk[:n]...)
			if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
				line := buf[:idx]
				if len(line) > 0 && line[len(line)-1] == '\r' {
					line = line[:len(line)-1]
				}
				return line, recvFDs, nil
			}
		}
		if err != nil {
			closeRecv()
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return nil, nil, io.ErrUnexpectedEOF
			}
			return nil, nil, err
		}
	}
}
