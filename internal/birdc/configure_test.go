package birdc

import (
	"bufio"
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

// scriptedServer serves the BIRD banner and then answers every command with
// reply, verbatim. The replies used below are raw captures from BIRD 2.17.5.
func scriptedServer(t *testing.T, reply string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bird.ctl")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				conn.Write([]byte(fixtureBanner))
				r := bufio.NewReader(conn)
				for {
					if _, err := r.ReadString('\n'); err != nil {
						return
					}
					if _, err := conn.Write([]byte(reply)); err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return path
}

// Only "0018 Reconfiguration confirmed" means BIRD kept an armed reconfigure.
// With no timer armed — the timeout already fired, BIRD restarted, or a plain
// `birdc configure` disarmed it — BIRD answers "0019 Nothing to do", which is
// not an 8xxx error but must not read as a successful confirm either: BIRD is
// running some other config, not the one birdy is about to record as kept.
func TestConfigureConfirmOnlyAcceptsConfirmed(t *testing.T) {
	cases := []struct {
		name     string
		reply    string
		wantOK   bool
		wantCode int
	}{
		{"armed", "0018 Reconfiguration confirmed\n", true, CodeReconfigConfirmed},
		{"nothing armed", "0019 Nothing to do\n", false, CodeNothingToDo},
		{"refused", "8007 Access denied\n", false, 8007},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{path: scriptedServer(t, tc.reply)}
			res, err := c.ConfigureConfirm(context.Background())
			if err != nil {
				t.Fatalf("confirm: %v", err)
			}
			if res.OK != tc.wantOK || res.Code != tc.wantCode {
				t.Fatalf("confirm on %q = OK %v code %d, want OK %v code %d",
					tc.reply, res.OK, res.Code, tc.wantOK, tc.wantCode)
			}
		})
	}
}

// BIRD reports a protocol it cannot reload — a BGP peer without route refresh,
// or any direct protocol — on a line of its own inside the reply, and still ends
// the reply with an ordinary 0000. Consecutive lines with the same code arrive as
// continuation lines of one block. Raw capture from BIRD 2.17.5, with a second
// failure appended to show the continuation form.
func TestReloadReportsFailedProtocols(t *testing.T) {
	reply := "0015-device1: reloading\n" +
		"8006-direct1: reload failed\n" +
		"0015-st1: reloading\n" +
		" b_rr: reloading\n" +
		"8006-b_norr: reload failed\n" +
		" edge2: reload failed\n" +
		"0000 \n"
	c := &Client{path: scriptedServer(t, reply)}
	res, err := c.Reload(context.Background())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !res.OK {
		t.Errorf("BIRD accepted the reload; OK should be true, message %q", res.Message)
	}
	want := []string{"direct1", "b_norr", "edge2"}
	if strings.Join(res.Failed, ",") != strings.Join(want, ",") {
		t.Fatalf("Failed = %v, want %v", res.Failed, want)
	}
}

// The reload command itself is the one write command whose spelling differs
// between the BIRD lines: 3.x dropped the bare `reload` form, so `reload all`
// there answers "9001 syntax error, unexpected ALL, expecting FILTERS or BGP"
// (raw capture from 3.3.4). The reply shape is unchanged, which is why only the
// command is branched: an accepted reload still ends 0000 and still lists the
// protocols it could not reload inside it.
func TestReloadUsesTheModeDialect(t *testing.T) {
	// Raw 3.3.4 capture, device/direct/kernel/static/rpki/bmp/bgp running: the
	// kernel, static and device protocols reload, the RPKI/BMP/BGP protocols are
	// reported as not UP, and only the direct protocol fails.
	const replyBird3 = "0015-kernel4: reloading\n" +
		" static_v4: reloading\n" +
		"0008-rpki1: is not UP\n" +
		" bmp1: is not UP\n" +
		" edge1: is not UP\n" +
		"0015-device1: reloading\n" +
		"8006-direct1: reload failed\n" +
		"0000 \n"
	cases := []struct {
		name       string
		mode       Mode
		reply      string
		wantCmd    string
		wantFailed []string
	}{
		{
			name: "bird 2 reloads every protocol", mode: Mode2,
			reply:   "0015-device1: reloading\n8006-direct1: reload failed\n0000 \n",
			wantCmd: "reload all", wantFailed: []string{"direct1"},
		},
		{
			name: "bird 3 reloads filters of every protocol", mode: Mode3,
			reply:   replyBird3,
			wantCmd: "reload filters all", wantFailed: []string{"direct1"},
		},
		{
			// The unset mode is the legacy path: a Client built without a mode
			// (every 2.x install) must still send the command BIRD 2 knows.
			name:    "unset mode keeps the legacy reload",
			reply:   "0015-device1: reloading\n8006-direct1: reload failed\n0000 \n",
			wantCmd: "reload all", wantFailed: []string{"direct1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, received := scriptedBird(t, map[string]string{"show status": fixtureBird3ShowStatus, tc.wantCmd: tc.reply})
			c := &Client{path: path, mode: tc.mode}

			res, err := c.Reload(context.Background())
			if err != nil {
				t.Fatalf("reload: %v", err)
			}
			if tc.mode == Mode3 && <-received != "show status" {
				t.Fatal("BIRD 3 reload omitted daemon verification")
			}
			if got := <-received; got != tc.wantCmd {
				t.Fatalf("commands sent = %q, want %q", got, tc.wantCmd)
			}
			if !res.OK {
				t.Errorf("BIRD accepted the reload; OK should be true, message %q", res.Message)
			}
			if got := strings.Join(res.Failed, ","); got != strings.Join(tc.wantFailed, ",") {
				t.Fatalf("Failed = %v, want %v", res.Failed, tc.wantFailed)
			}
		})
	}
}

func TestBird3WriteChecksDaemonOnTheCommandSocket(t *testing.T) {
	for _, version := range []string{"2.17.1", "3.4.0", ""} {
		t.Run(version, func(t *testing.T) {
			path, sent := scriptedBird(t, map[string]string{
				"show status": "1000-BIRD " + version + "\n0013 Daemon is up and running\n",
			})
			c := &Client{path: path, mode: Mode3}
			if _, err := c.Reload(context.Background()); err == nil {
				t.Fatal("reload accepted an unverified daemon")
			}
			if got := <-sent; got != "show status" {
				t.Fatalf("sent %q before verifying the daemon", got)
			}
			select {
			case got := <-sent:
				t.Fatalf("sent %q to an unverified daemon", got)
			default:
			}
		})
	}
}

// silentAfterCommand serves the banner, reads one command and hangs up without
// answering: BIRD got the command but its reply never reached birdy.
func silentAfterCommand(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bird.ctl")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Write([]byte(fixtureBanner))
			bufio.NewReader(conn).ReadString('\n')
			conn.Close()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return path
}

// A `configure timeout` whose reply is lost may have armed the new config: the
// caller must be able to tell that apart from a command BIRD never received,
// which certainly changed nothing.
func TestConfigureErrorAfterSendIsUncertain(t *testing.T) {
	c := &Client{path: silentAfterCommand(t)}
	_, err := c.ConfigureTimeout(context.Background(), 60, true)
	if !errors.Is(err, ErrNoReply) {
		t.Fatalf("lost reply: err = %v, want ErrNoReply", err)
	}

	c = &Client{path: filepath.Join(t.TempDir(), "no-bird.ctl")}
	_, err = c.ConfigureTimeout(context.Background(), 60, true)
	if err == nil || errors.Is(err, ErrNoReply) {
		t.Fatalf("unreachable socket: err = %v, want a plain error (nothing was sent)", err)
	}
}
