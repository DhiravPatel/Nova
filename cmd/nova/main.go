// Command nova is the whole product in one file. Its first argument chooses
// the role; every role runs under its own account (chapter 2.2).
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/broker"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/ctl"
	"github.com/nova-desktop/nova/internal/helper"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/modules"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/preview"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/setup"
	"github.com/nova-desktop/nova/internal/ticket"
	"github.com/nova-desktop/nova/internal/updater"
	"github.com/nova-desktop/nova/internal/web"
	"github.com/nova-desktop/nova/internal/worker"
	webui "github.com/nova-desktop/nova/web"
)

// version is set by the build.
var version = "0.1.0-dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	d := paths.FromEnv()
	level := slog.LevelInfo
	if d.Dev || os.Getenv("NOVA_DEBUG") == "1" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	role, args := "", []string{}
	if len(os.Args) > 1 {
		role, args = os.Args[1], os.Args[2:]
	}
	log = log.With("part", role)
	slog.SetDefault(log)
	var err error
	switch role {
	case "core":
		err = runCore(ctx, d, log)
	case "web":
		err = runWeb(ctx, d, log)
	case "preview":
		err = runPreview(ctx, d, log)
	case "worker":
		err = runWorker(ctx, d, log)
	case "helper":
		err = runPart(ctx, d, log, helper.Registry(), "helper", "", d.HelperSocket(), 30*time.Second)
	case "broker":
		r := ops.New("broker")
		broker.Register(r)
		err = runPart(ctx, d, log, r, "broker", "", d.BrokerSocket(), time.Minute)
	case "updater":
		err = updater.Run(ctx, d, version, args, log)
	case "setup":
		err = install.Setup(ctx, d, version, len(args) > 0 && args[0] == "upgrade", os.Stdout)
	case "dev":
		err = runDev(ctx, args)
	case "version", "--version":
		fmt.Println(version)
	default:
		if fn := extra[role]; fn != nil {
			err = fn(ctx, d, args)
			break
		}
		os.Exit(ctl.Run(ctx, d, version, os.Args[1:], os.Stdout, os.Stderr))
	}
	if err != nil {
		log.Error("ended with an error", "err", err)
		os.Exit(1)
	}
}

// uidOf returns the account of a part. In development everything runs as the
// present user.
func uidOf(d paths.Dirs, account string) (uint32, error) {
	if d.Dev {
		return uint32(os.Getuid()), nil
	}
	uid, _, err := setup.UID(account)
	return uint32(uid), err
}

func workerDials(d paths.Dirs) core.Dials {
	return core.Dials{Worker: func(a string) rpc.Dialer { return rpc.Unix(d.WorkerSocket(a)) }, Helper: rpc.Unix(d.HelperSocket()), Broker: rpc.Unix(d.BrokerSocket())}
}

func runCore(ctx context.Context, d paths.Dirs, log *slog.Logger) (err error) {
	mark, end := countStart(ctx, d)
	defer func() { end(err) }()
	key, err := core.LoadKey(d.TicketKey())
	if err != nil {
		return fmt.Errorf("signing key: %w (run `nova setup`)", err)
	}
	webUID, err := uidOf(d, setup.WebAccount)
	if err != nil {
		return err
	}
	k, err := core.New(ctx, core.Options{Dirs: d, Log: log, Version: version, Key: key, Dials: workerDials(d)})
	if err != nil {
		return err
	}
	defer k.Close()
	if err := modules.RegisterFor(k, mark); err != nil {
		return err
	}
	if err := k.Start(); err != nil {
		return err
	}
	l, err := rpc.Listen(d.CoreSocket(), 0o600)
	if err != nil {
		return err
	}
	notifyReady()
	srv := &rpc.Server{Allow: rpc.AllowUIDs(webUID, 0), Handler: k.Handler(webUID), Log: log, MaxCalls: 4096}
	return srv.Serve(ctx, l)
}

func listenLocal(port string) ([]net.Listener, error) {
	var out []net.Listener
	for _, a := range []string{"127.0.0.1", "::1"} {
		l, err := net.Listen("tcp", net.JoinHostPort(a, port))
		if err != nil {
			if a == "::1" && len(out) > 0 {
				continue // a server without version 6 addresses
			}
			return nil, fmt.Errorf("port %s: %w", port, err)
		}
		out = append(out, l)
	}
	return out, nil
}

func envOr(k, v string) string {
	if s := os.Getenv(k); s != "" {
		return s
	}
	return v
}

func runWeb(ctx context.Context, d paths.Dirs, log *slog.Logger) error {
	ls, err := listenLocal(envOr("NOVA_PORT", "8443"))
	if err != nil {
		return err
	}
	pp, err := strconv.Atoi(envOr("NOVA_PREVIEW_PORT", "8444"))
	if err != nil {
		return err
	}
	s := &web.Server{Core: rpc.Unix(d.CoreSocket()), UI: webui.Files(), Log: log, PreviewPort: pp}
	notifyReady()
	defer runDoor(ctx, d, s)()
	return s.Serve(ctx, ls...)
}

func runPreview(ctx context.Context, d paths.Dirs, log *slog.Logger) error {
	ls, err := listenLocal(envOr("NOVA_PREVIEW_PORT", "8444"))
	if err != nil {
		return err
	}
	notifyReady()
	defer runGate(ctx, d, log)()
	return preview.Serve(ctx, preview.Options{Core: rpc.Unix(d.CoreSocket()), Log: log}, ls...)
}

func runWorker(ctx context.Context, d paths.Dirs, log *slog.Logger) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	if u.Uid == "0" {
		return errors.New("a session worker never runs as root")
	}
	return runPart(ctx, d, log, worker.Registry(), "worker", u.Username, d.WorkerSocket(u.Username), 0)
}

func runPart(ctx context.Context, d paths.Dirs, log *slog.Logger, r *ops.Registry, name, account, sock string, idle time.Duration) error {
	pub, err := os.ReadFile(d.TicketPublic())
	if err != nil {
		return err
	}
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("the key for checking tickets is damaged")
	}
	coreUID, err := uidOf(d, setup.CoreAccount)
	if err != nil {
		return err
	}
	if d.Dev {
		idle = 0
	}
	l, err := rpc.Listen(sock, 0o600)
	if err != nil {
		return err
	}
	notifyReady()
	srv := &rpc.Server{Allow: rpc.AllowUIDs(coreUID), Handler: r.Handler(ticket.NewVerifier(pub, name, account), log), Log: log, Idle: idle}
	return srv.Serve(ctx, l)
}

// notifyReady tells systemd that this part answers now.
func notifyReady() {
	s := os.Getenv("NOTIFY_SOCKET")
	if s == "" {
		return
	}
	os.Unsetenv("NOTIFY_SOCKET")
	if strings.HasPrefix(s, "@") {
		s = "\x00" + s[1:]
	}
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: s, Net: "unixgram"})
	if err != nil {
		return
	}
	defer c.Close()
	_, _ = c.Write([]byte("READY=1"))
}
