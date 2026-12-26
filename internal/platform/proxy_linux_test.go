//go:build linux && !android

package platform

import (
	"errors"
	"strings"
	"testing"
)

func TestLinuxProxyDriver_GNOMEAndKDE_Mocked(t *testing.T) {
	// 1. Unsupported desktop (neither gsettings nor KDE tools).
	unsupported := &linuxProxyDriver{
		lookPath: func(string) (string, error) { return "", errors.New("not found") },
		getenv:   func(string) string { return "i3" },
		homeDir:  func() (string, error) { return "/tmp", nil },
		run:      func(string, ...string) ([]byte, error) { return nil, errors.New("unexpected") },
	}
	if err := unsupported.Supported(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported.Supported() = %v, want ErrUnsupported", err)
	}

	// 2. GNOME + KDE session: write updates both GNOME gsettings and KDE kioslaverc + dbus-send.
	gstore := map[string]string{
		"org.gnome.system.proxy mode":           "'none'",
		"org.gnome.system.proxy autoconfig-url": "''",
		"org.gnome.system.proxy ignore-hosts":   "['localhost', '127.0.0.0/8', '::1']",
		"org.gnome.system.proxy.http host":      "''",
		"org.gnome.system.proxy.http port":      "0",
		"org.gnome.system.proxy.https host":     "''",
		"org.gnome.system.proxy.https port":     "0",
		"org.gnome.system.proxy.ftp host":       "''",
		"org.gnome.system.proxy.ftp port":       "0",
		"org.gnome.system.proxy.socks host":     "''",
		"org.gnome.system.proxy.socks port":     "0",
	}
	kstore := map[string]string{
		"ProxyType":           "0",
		"httpProxy":           "",
		"httpsProxy":          "",
		"ftpProxy":            "",
		"socksProxy":          "",
		"NoProxyFor":          "localhost,127.0.0.0/8,::1",
		"Proxy Config Script": "",
	}
	dbusNotified := 0

	drv := &linuxProxyDriver{
		lookPath: func(name string) (string, error) {
			switch name {
			case "gsettings", "kreadconfig6", "kwriteconfig6", "dbus-send":
				return "/usr/bin/" + name, nil
			default:
				return "", errors.New("not found")
			}
		},
		getenv: func(k string) string {
			if k == "XDG_CURRENT_DESKTOP" {
				return "KDE"
			}
			if k == "XDG_CONFIG_HOME" {
				return "/tmp/kde-test-cfg"
			}
			return ""
		},
		homeDir: func() (string, error) { return "/tmp/home", nil },
		run: func(name string, args ...string) ([]byte, error) {
			switch {
			case strings.HasSuffix(name, "gsettings"):
				switch args[0] {
				case "list-schemas":
					return []byte("org.gnome.system.proxy\n"), nil
				case "get":
					return []byte(gstore[args[1]+" "+args[2]] + "\n"), nil
				case "set":
					val := args[3]
					if args[2] == "host" || args[2] == "mode" || args[2] == "autoconfig-url" {
						val = "'" + val + "'"
					}
					gstore[args[1]+" "+args[2]] = val
					return nil, nil
				}
			case strings.HasSuffix(name, "kreadconfig6"):
				return []byte(kstore[args[5]] + "\n"), nil
			case strings.HasSuffix(name, "kwriteconfig6"):
				kstore[args[5]] = args[len(args)-1]
				return nil, nil
			case strings.HasSuffix(name, "dbus-send"):
				dbusNotified++
				return nil, nil
			}
			return nil, errors.New("unexpected command")
		},
	}

	if err := drv.Supported(); err != nil {
		t.Fatalf("drv.Supported(): %v", err)
	}
	want, err := ManualProxyState("127.0.0.1:8080", "127.0.0.1:1080", []string{"localhost", "127.0.0.0/8", "::1"})
	if err != nil {
		t.Fatalf("ManualProxyState: %v", err)
	}
	if err := drv.WriteState(want); err != nil {
		t.Fatalf("WriteState: %v", err)
	}
	if dbusNotified != 1 {
		t.Fatalf("dbus-send notifications = %d, want 1", dbusNotified)
	}
	if gstore["org.gnome.system.proxy mode"] != "'manual'" {
		t.Fatalf("GNOME mode not updated under KDE: %q", gstore["org.gnome.system.proxy mode"])
	}
	got, err := drv.ReadState()
	if err != nil {
		t.Fatalf("ReadState: %v", err)
	}
	if !got.Equal(want) {
		t.Fatalf("ReadState() = %+v, want %+v", got, want)
	}

	// Test PAC restore on GNOME-only session.
	gnomeOnly := &linuxProxyDriver{
		lookPath: func(name string) (string, error) {
			if name == "gsettings" {
				return "/usr/bin/gsettings", nil
			}
			return "", errors.New("not found")
		},
		getenv:  func(string) string { return "GNOME" },
		homeDir: func() (string, error) { return "/tmp/home", nil },
		run:     drv.run,
	}
	pac := ProxyState{
		Enabled: true,
		Mode:    ProxyModePAC,
		PACURL:  "http://pac.local/wpad.dat",
	}
	if err := gnomeOnly.WriteState(pac); err != nil {
		t.Fatalf("gnomeOnly.WriteState(pac): %v", err)
	}
	gotPAC, err := gnomeOnly.ReadState()
	if err != nil {
		t.Fatalf("gnomeOnly.ReadState(): %v", err)
	}
	if !gotPAC.Equal(pac) {
		t.Fatalf("gnomeOnly PAC readback = %+v, want %+v", gotPAC, pac)
	}
}

func newMockMixedLinuxProxyHarness() (drv *linuxProxyDriver, gstore, kstore map[string]string, failKDEWrite *bool) {
	gstore = map[string]string{
		"org.gnome.system.proxy mode":           "'none'",
		"org.gnome.system.proxy autoconfig-url": "''",
		"org.gnome.system.proxy ignore-hosts":   "['localhost', '127.0.0.0/8', '::1']",
		"org.gnome.system.proxy.http host":      "''",
		"org.gnome.system.proxy.http port":      "0",
		"org.gnome.system.proxy.https host":     "''",
		"org.gnome.system.proxy.https port":     "0",
		"org.gnome.system.proxy.ftp host":       "''",
		"org.gnome.system.proxy.ftp port":       "0",
		"org.gnome.system.proxy.socks host":     "''",
		"org.gnome.system.proxy.socks port":     "0",
	}
	kstore = map[string]string{
		"ProxyType":           "0",
		"httpProxy":           "",
		"httpsProxy":          "",
		"ftpProxy":            "",
		"socksProxy":          "",
		"NoProxyFor":          "localhost,127.0.0.0/8,::1",
		"Proxy Config Script": "",
	}
	failKDE := false
	failKDEWrite = &failKDE

	drv = &linuxProxyDriver{
		lookPath: func(name string) (string, error) {
			switch name {
			case "gsettings", "kreadconfig6", "kwriteconfig6", "dbus-send":
				return "/usr/bin/" + name, nil
			default:
				return "", errors.New("not found")
			}
		},
		getenv: func(k string) string {
			if k == "XDG_CURRENT_DESKTOP" {
				return "KDE"
			}
			if k == "XDG_CONFIG_HOME" {
				return "/tmp/kde-test-cfg"
			}
			return ""
		},
		homeDir: func() (string, error) { return "/tmp/home", nil },
		run: func(name string, args ...string) ([]byte, error) {
			switch {
			case strings.HasSuffix(name, "gsettings"):
				switch args[0] {
				case "list-schemas":
					return []byte("org.gnome.system.proxy\n"), nil
				case "get":
					return []byte(gstore[args[1]+" "+args[2]] + "\n"), nil
				case "set":
					val := args[3]
					if args[2] == "host" || args[2] == "mode" || args[2] == "autoconfig-url" {
						val = "'" + val + "'"
					}
					gstore[args[1]+" "+args[2]] = val
					return nil, nil
				}
			case strings.HasSuffix(name, "kreadconfig6"):
				return []byte(kstore[args[5]] + "\n"), nil
			case strings.HasSuffix(name, "kwriteconfig6"):
				if *failKDEWrite {
					return nil, errors.New("simulated kwriteconfig6 failure")
				}
				kstore[args[5]] = args[len(args)-1]
				return nil, nil
			case strings.HasSuffix(name, "dbus-send"):
				return nil, nil
			}
			return nil, errors.New("unexpected command")
		},
	}
	return drv, gstore, kstore, failKDEWrite
}

// Regression test for mixed GNOME+KDE session (KDE=none, GNOME=PAC):
// Apply and Restore must preserve each mechanism's independent original state.
func TestProxyManager_MixedGNOMEAndKDE_PreservesIndependentStates(t *testing.T) {
	drv, gstore, kstore, _ := newMockMixedLinuxProxyHarness()
	gstore["org.gnome.system.proxy mode"] = "'auto'"
	gstore["org.gnome.system.proxy autoconfig-url"] = "'http://pac.local/test'"

	want, err := ManualProxyState("127.0.0.1:8080", "127.0.0.1:1080", []string{"localhost", "127.0.0.0/8", "::1"})
	if err != nil {
		t.Fatalf("ManualProxyState: %v", err)
	}

	dir := t.TempDir()
	mgr, err := NewProxyManager(dir, drv)
	if err != nil {
		t.Fatalf("NewProxyManager: %v", err)
	}
	if err := mgr.Apply(want); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Both mechanisms should now have the applied manual state.
	if gstore["org.gnome.system.proxy mode"] != "'manual'" {
		t.Fatalf("GNOME mode after Apply = %q, want 'manual'", gstore["org.gnome.system.proxy mode"])
	}
	if kstore["ProxyType"] != "1" {
		t.Fatalf("KDE ProxyType after Apply = %q, want 1", kstore["ProxyType"])
	}

	// Verify per-mechanism originals were persisted in the journal.
	j, err := readProxyJournal(mgr.JournalPath())
	if err != nil {
		t.Fatalf("readProxyJournal: %v", err)
	}
	if len(j.MechanismOriginals) != 2 {
		t.Fatalf("MechanismOriginals len = %d, want 2", len(j.MechanismOriginals))
	}
	if j.MechanismOriginals["gnome"].Mode != ProxyModePAC || j.MechanismOriginals["gnome"].PACURL != "http://pac.local/test" {
		t.Fatalf("journal gnome original = %+v, want PAC http://pac.local/test", j.MechanismOriginals["gnome"])
	}
	if j.MechanismOriginals["kde"].Mode != ProxyModeNone {
		t.Fatalf("journal kde original = %+v, want none", j.MechanismOriginals["kde"])
	}

	if err := mgr.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if gstore["org.gnome.system.proxy mode"] != "'auto'" {
		t.Fatalf("GNOME mode after Restore = %q, want 'auto'", gstore["org.gnome.system.proxy mode"])
	}
	if gstore["org.gnome.system.proxy autoconfig-url"] != "'http://pac.local/test'" {
		t.Fatalf("GNOME PAC URL after Restore = %q, want 'http://pac.local/test'", gstore["org.gnome.system.proxy autoconfig-url"])
	}
	if kstore["ProxyType"] != "0" {
		t.Fatalf("KDE ProxyType after Restore = %q, want 0", kstore["ProxyType"])
	}
}

// Partial conflict test: user changes one mechanism externally while running;
// Restore preserves the user's change on that mechanism while restoring the
// unmodified mechanism back to its own original state.
func TestProxyManager_MixedGNOMEAndKDE_PartialConflictAndRetry(t *testing.T) {
	t.Run("kde_modified_externally_gnome_still_restores", func(t *testing.T) {
		drv, gstore, kstore, _ := newMockMixedLinuxProxyHarness()
		gstore["org.gnome.system.proxy mode"] = "'auto'"
		gstore["org.gnome.system.proxy autoconfig-url"] = "'http://pac.local/test'"

		want, _ := ManualProxyState("127.0.0.1:8080", "127.0.0.1:1080", nil)
		mgr, err := NewProxyManager(t.TempDir(), drv)
		if err != nil {
			t.Fatalf("NewProxyManager: %v", err)
		}
		if err := mgr.Apply(want); err != nil {
			t.Fatalf("Apply: %v", err)
		}

		// User changes KDE to a custom corporate proxy externally.
		kstore["ProxyType"] = "1"
		kstore["httpProxy"] = "http://10.0.0.5 3128"

		err = mgr.Restore()
		if !errors.Is(err, ErrProxyConflict) {
			t.Fatalf("Restore err = %v, want ErrProxyConflict", err)
		}
		// GNOME must still be restored to its PAC state!
		if gstore["org.gnome.system.proxy mode"] != "'auto'" || gstore["org.gnome.system.proxy autoconfig-url"] != "'http://pac.local/test'" {
			t.Fatalf("GNOME was not restored cleanly: mode=%q pac=%q", gstore["org.gnome.system.proxy mode"], gstore["org.gnome.system.proxy autoconfig-url"])
		}
		// KDE must preserve user's custom setting!
		if kstore["httpProxy"] != "http://10.0.0.5 3128" || kstore["ProxyType"] != "1" {
			t.Fatalf("KDE user change was clobbered: type=%q http=%q", kstore["ProxyType"], kstore["httpProxy"])
		}
	})

	t.Run("gnome_modified_externally_kde_still_restores", func(t *testing.T) {
		drv, gstore, kstore, _ := newMockMixedLinuxProxyHarness()
		kstore["ProxyType"] = "1"
		kstore["httpProxy"] = "http://10.9.9.9 8888"
		kstore["httpsProxy"] = "http://10.9.9.9 8888"
		kstore["ftpProxy"] = "http://10.9.9.9 8888"

		want, _ := ManualProxyState("127.0.0.1:8080", "127.0.0.1:1080", nil)
		mgr, err := NewProxyManager(t.TempDir(), drv)
		if err != nil {
			t.Fatalf("NewProxyManager: %v", err)
		}
		if err := mgr.Apply(want); err != nil {
			t.Fatalf("Apply: %v", err)
		}

		// User changes GNOME to PAC externally.
		gstore["org.gnome.system.proxy mode"] = "'auto'"
		gstore["org.gnome.system.proxy autoconfig-url"] = "'http://user.local/new.pac'"

		err = mgr.Restore()
		if !errors.Is(err, ErrProxyConflict) {
			t.Fatalf("Restore err = %v, want ErrProxyConflict", err)
		}
		// KDE must be restored to its original custom proxy!
		if kstore["ProxyType"] != "1" || kstore["httpProxy"] != "http://10.9.9.9 8888" {
			t.Fatalf("KDE was not restored: type=%q http=%q", kstore["ProxyType"], kstore["httpProxy"])
		}
		// GNOME must preserve user's new PAC!
		if gstore["org.gnome.system.proxy mode"] != "'auto'" || gstore["org.gnome.system.proxy autoconfig-url"] != "'http://user.local/new.pac'" {
			t.Fatalf("GNOME user change was clobbered: mode=%q pac=%q", gstore["org.gnome.system.proxy mode"], gstore["org.gnome.system.proxy autoconfig-url"])
		}
	})

	t.Run("partial_restore_failure_retains_remaining_and_retries", func(t *testing.T) {
		drv, gstore, kstore, failKDEWrite := newMockMixedLinuxProxyHarness()
		gstore["org.gnome.system.proxy mode"] = "'auto'"
		gstore["org.gnome.system.proxy autoconfig-url"] = "'http://pac.local/test'"

		want, _ := ManualProxyState("127.0.0.1:8080", "127.0.0.1:1080", nil)
		mgr, err := NewProxyManager(t.TempDir(), drv)
		if err != nil {
			t.Fatalf("NewProxyManager: %v", err)
		}
		if err := mgr.Apply(want); err != nil {
			t.Fatalf("Apply: %v", err)
		}

		// Fail KDE write during first Restore; GNOME restores, KDE stays in journal.
		*failKDEWrite = true
		if err := mgr.Restore(); err == nil {
			t.Fatal("expected error when KDE write fails during Restore")
		}
		if gstore["org.gnome.system.proxy mode"] != "'auto'" {
			t.Fatalf("GNOME should already be restored to 'auto', got %q", gstore["org.gnome.system.proxy mode"])
		}

		// Retry after KDE recovers: must restore KDE cleanly without conflict on GNOME.
		*failKDEWrite = false
		if err := mgr.Restore(); err != nil {
			t.Fatalf("Restore retry failed: %v", err)
		}
		if kstore["ProxyType"] != "0" {
			t.Fatalf("KDE ProxyType after retry = %q, want 0", kstore["ProxyType"])
		}
		if gstore["org.gnome.system.proxy mode"] != "'auto'" {
			t.Fatalf("GNOME mode after retry = %q, want 'auto'", gstore["org.gnome.system.proxy mode"])
		}
	})
}
