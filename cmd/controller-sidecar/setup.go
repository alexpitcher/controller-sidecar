package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/setup"
)

// systemd unit written by setup: everything else lives in the config file.
const unitTemplate = `[Unit]
Description=controller-sidecar: UniFi compatibility sidecar for Aruba CX and Mist
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=controller-sidecar
Group=controller-sidecar
StateDirectory=controller-sidecar
StateDirectoryMode=0700
ExecStart=%s run -config %s
Restart=on-failure
RestartSec=10
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6
RestrictNamespaces=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallFilter=@system-service
CapabilityBoundingSet=
AmbientCapabilities=
ReadOnlyPaths=%s

[Install]
WantedBy=multi-user.target
`

func setupMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("config-dir", "/etc/controller-sidecar", "where config.yaml and the secret files are written")
	noSvc := fs.Bool("no-service", false, "write the files only; do not install or start the systemd service")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	in := bufio.NewReader(os.Stdin)
	env := setup.Env{
		In: in, Out: out, ConfigDir: *dir,
		ReadSecret:       func(p string) (string, error) { return readSecret(in, out, p) },
		FetchFingerprint: aoscx.FetchLeafFingerprint,
		CXPorts:          setup.CXPortsViaREST,
		CXVersion:        aoscx.DiscoverVersion,
		MistSites: func(ctx context.Context, base, tok string) ([]mist.Site, error) {
			d, err := mist.NewDiscoverer(base, tok, nil)
			if err != nil {
				return nil, err
			}
			return d.Sites(ctx)
		},
		MistAPs: func(ctx context.Context, base, tok, site string) ([]mist.AP, error) {
			d, err := mist.NewDiscoverer(base, tok, nil)
			if err != nil {
				return nil, err
			}
			return d.APs(ctx, site)
		},
	}
	// A prompt blocks on a read that a cancelled context cannot interrupt, so Ctrl-C
	// (or SIGTERM) used to look ignored (lab tester, 2026-12-08). Until the answers are
	// complete, a signal ends setup: typing is shown again, and nothing has been written.
	runDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			if r := hiddenRestore.Load(); r != nil {
				(*r)()
			}
			fmt.Fprintln(out, "\nInterrupted. Nothing was written.")
			os.Exit(130)
		case <-runDone:
		}
	}()
	res, err := setup.Run(ctx, env)
	close(runDone)
	if err != nil {
		return err
	}
	if err := setup.Write(res, *dir); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nWrote %s (secrets are in the same folder, readable only by the service).\n", res.ConfigPath)
	if *noSvc {
		fmt.Fprintf(out, "Start it with:  controller-sidecar run -config %s\n", res.ConfigPath)
		return nil
	}
	if err := installService(out, *dir); err != nil {
		if _, e := os.Stat("/.dockerenv"); e == nil {
			fmt.Fprintf(out, "\nNo service is installed inside a container. The files are in place; leave the container and start it with:\n  docker compose -f deploy/container/compose.yaml up -d\n")
			return nil
		}
		fmt.Fprintf(out, "\nThe service was not installed: %v\nThe files are in place; run it by hand with:\n  controller-sidecar run -config %s\n", err, res.ConfigPath)
		return nil
	}
	fmt.Fprintf(out, "\nInstalled and started the service.\n")
	fmt.Fprintf(out, "Next:  1) in your UniFi controller, open Devices; the switch")
	if res.APMAC != "" {
		fmt.Fprintf(out, " and the access point")
	}
	fmt.Fprintf(out, " will appear as pending: click Adopt on each (if one is already adopted, nothing to do).\n")
	fmt.Fprintf(out, "       2) then run  sudo controller-sidecar doctor -config %s   (before the devices are adopted it reports the service as unhealthy; that is expected)\n", res.ConfigPath)
	return nil
}

// hiddenRestore turns terminal echo back on; set while a secret is being typed.
var hiddenRestore atomic.Pointer[func()]

// readSecret reads one line without echo when stdin is a terminal.
func readSecret(in *bufio.Reader, out io.Writer, prompt string) (string, error) {
	fmt.Fprint(out, prompt)
	tty := false
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		tty = true
		restore, herr := hideTyping(os.Stdin.Fd())
		if herr != nil {
			// Never echo a password or token: stop and say how to give it another way.
			return "", fmt.Errorf("cannot hide what you type here (%v); nothing was written. Run setup from a normal terminal (in a container: docker compose run --rm setup with a TTY, i.e. without -T)", herr)
		}
		hiddenRestore.Store(&restore)
		defer func() { hiddenRestore.Store(nil); restore(); fmt.Fprintln(out) }()
	}
	s, err := in.ReadString('\n')
	if err != nil && s == "" {
		return "", errors.New("input ended before the setup was finished (nothing was written)")
	}
	_ = tty
	return strings.TrimRight(s, "\r\n"), nil
}

func installService(out io.Writer, dir string) error {
	if os.Geteuid() != 0 {
		return errors.New("installing a service needs root: re-run with sudo, or use -no-service")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemd was not found on this machine")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dest := "/usr/local/bin/controller-sidecar"
	if self != dest {
		b, err := os.ReadFile(self)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dest+".new", b, 0o755); err != nil {
			return err
		}
		if err := os.Rename(dest+".new", dest); err != nil {
			return err
		}
	}
	if _, err := user.Lookup("controller-sidecar"); err != nil {
		if o, err := exec.Command("useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", "controller-sidecar").CombinedOutput(); err != nil {
			return fmt.Errorf("creating the service user: %v: %s", err, o)
		}
	}
	u, err := user.Lookup("controller-sidecar")
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents { // the sidecar rejects secrets it does not own
		if err := os.Chown(filepath.Join(dir, e.Name()), uid, gid); err != nil {
			return err
		}
	}
	unit := fmt.Sprintf(unitTemplate, dest, filepath.Join(dir, "config.yaml"), dir)
	if err := os.WriteFile("/etc/systemd/system/controller-sidecar.service", []byte(unit), 0o644); err != nil {
		return err
	}
	for _, c := range [][]string{{"daemon-reload"}, {"enable", "--now", "controller-sidecar"}} {
		if o, err := exec.Command("systemctl", c...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v: %s", c[0], err, o)
		}
	}
	return nil
}
