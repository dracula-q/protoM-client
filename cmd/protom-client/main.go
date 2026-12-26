// protom-client runs the local SOCKS5 (and optional HTTP) entry and a protoM
// client, with one or several servers.
//
// Usage:
//
//	protom-client -config client.json
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	transport "github.com/dracula-q/protoM/apis/client"
	config "github.com/dracula-q/protoM/apis/profile"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/diag"
	"github.com/dracula-q/protoM-client/internal/httpproxy"
	"github.com/dracula-q/protoM-client/internal/socks5"
)

func isLoopbackListen(addr string) bool {
	return core.IsLoopbackListen(addr)
}

func warnOpenLocalProxies(cfg *config.Client) {
	if cfg.SOCKS5Auth != nil {
		return
	}
	if !isLoopbackListen(cfg.SOCKS5) {
		log.Printf("WARNING: socks5 listens on non-loopback address %s without socks5_auth", cfg.SOCKS5)
	}
	if cfg.HTTP != "" && !isLoopbackListen(cfg.HTTP) {
		log.Printf("WARNING: http listens on non-loopback address %s without socks5_auth", cfg.HTTP)
	}
}

func main() {
	cfgPath := flag.String("config", "client.json", "configuration file")
	version := flag.Bool("version", false, "print the version, then exit")
	check := flag.Bool("check", false, "measure the path to each server, print a report, then exit")
	testConfig := flag.Bool("test-config", false, "validate the configuration file, then exit")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatalf("unexpected arguments: %s (use -config FILE)", strings.Join(flag.Args(), " "))
	}
	if *version {
		fmt.Println("protoM", transport.Version)
		return
	}
	if *testConfig && *check {
		log.Fatal("-test-config and -check cannot be used together")
	}

	cfg, err := config.LoadClient(*cfgPath)
	if err != nil {
		log.Fatalf("loading config: %v", err)
	}
	servers, err := cfg.Servers()
	if err != nil {
		log.Fatalf("loading config: %v", err)
	}
	if *testConfig {
		warnOpenLocalProxies(cfg)
		if cfg.HTTP != "" {
			fmt.Printf("config OK: socks5=%s http=%s servers=%d\n", cfg.SOCKS5, cfg.HTTP, len(servers))
		} else {
			fmt.Printf("config OK: socks5=%s servers=%d\n", cfg.SOCKS5, len(servers))
		}
		return
	}

	notice := func(msg string) { log.Print(msg) }
	clientCfg := func(s config.Link) transport.ClientConfig {
		return core.BuildClientConfig(s, cfg, core.SocketHooks{}, notice)
	}

	if *check {
		failed := false
		for i, s := range servers {
			name := s.Name
			if name == "" {
				name = fmt.Sprintf("server %d (%s)", i+1, s.Server)
			}
			if !diag.Run(diag.Target{Name: name, Cfg: clientCfg(s)}, diag.Options{}, os.Stdout).Connected {
				failed = true
			}
		}
		if failed {
			os.Exit(1)
		}
		return
	}

	rt, err := core.BuildRuntime(cfg, core.RuntimeOptions{Notice: notice})
	if err != nil {
		log.Fatalf("balance: %v", err)
	}
	defer rt.Close()
	clients := rt.Clients
	bal := rt.Balancer

	dial := func(a mux.Addr, first []byte) (*mux.Stream, error) {
		st, err := bal.Open(a, first)
		if err != nil {
			// The server is silent about every failure, so this log
			// is the only place a user can learn what went wrong. It
			// does not name the target.
			log.Printf("tunnel: %v", err)
		}
		return st, err
	}

	var authUser, authPass string
	if cfg.SOCKS5Auth != nil {
		authUser, authPass = cfg.SOCKS5Auth.Username, cfg.SOCKS5Auth.Password
	}
	warnOpenLocalProxies(cfg)

	socksCfg := socks5.Config{
		Listen:        cfg.SOCKS5,
		FirstDataWait: 50 * time.Millisecond,
		Username:      authUser,
		Password:      authPass,
		Dial:          dial,
		UDP: func(recv func(mux.Addr, []byte)) (socks5.Association, error) {
			a, err := bal.DialUDP(recv)
			if err != nil {
				log.Printf("tunnel: %v", err)
				return nil, err
			}
			return a, nil
		},
	}
	if cfg.QUICBlocked() {
		socksCfg.DropUDP = func(dst mux.Addr) bool { return dst.Port == 443 }
	}
	entry := socks5.New(socksCfg)
	if err := entry.Listen(); err != nil {
		log.Fatalf("socks5 listen: %v", err)
	}

	var httpEntry *httpproxy.Server
	if cfg.HTTP != "" {
		httpEntry = httpproxy.New(httpproxy.Config{
			Listen:   cfg.HTTP,
			Username: authUser,
			Password: authPass,
			Dial:     dial,
		})
		if err := httpEntry.Listen(); err != nil {
			entry.Close()
			log.Fatalf("http listen: %v", err)
		}
		log.Printf("protoM %s client: SOCKS5 on %s, HTTP on %s, %d server(s)",
			transport.Version, entry.Addr(), httpEntry.Addr(), len(servers))
	} else {
		log.Printf("protoM %s client: SOCKS5 on %s, %d server(s)", transport.Version, entry.Addr(), len(servers))
	}

	stopStatus := watchStatusSignal(func() {
		bs := bal.Status()
		for i, tc := range clients {
			cs := tc.Status()
			name := servers[i].Name
			if name == "" {
				name = servers[i].Server
			}
			log.Printf("status [%s]: pool=%d streams=%d cutoff=%d failures=%d cooling=%t",
				name, cs.PoolConns, cs.ActiveStreams, cs.CutoffLimit, bs[i].Failures, bs[i].Cooling)
		}
	})
	defer stopStatus()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		log.Print("shutting down")
		entry.Close()
		if httpEntry != nil {
			httpEntry.Close()
		}
	}()

	errCh := make(chan error, 2)
	if httpEntry != nil {
		go func() { errCh <- httpEntry.Serve() }()
	}
	go func() { errCh <- entry.Serve() }()

	if err := <-errCh; err != nil {
		entry.Close()
		if httpEntry != nil {
			httpEntry.Close()
		}
		log.Fatalf("serve: %v", err)
	}
	if httpEntry != nil {
		if err := <-errCh; err != nil {
			log.Fatalf("http serve: %v", err)
		}
	}
}
