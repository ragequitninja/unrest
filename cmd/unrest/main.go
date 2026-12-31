// Command unrest backs up an Unraid server's settings, its apps and
// its owner's folders with restic, and puts them back. serve is the daemon,
// event is for emhttp's scripts, and the rest are for a console without the
// webGui.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/boot"
	console "github.com/ragequitninja/unrest/internal/cli"
	"github.com/ragequitninja/unrest/internal/docker"
	"github.com/ragequitninja/unrest/internal/engine"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/notify"
	"github.com/ragequitninja/unrest/internal/product"
	"github.com/ragequitninja/unrest/internal/push"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/run"
	"github.com/ragequitninja/unrest/internal/server"
)

// version is set by the release build.
var version = "dev"

const (
	flagRun    = "run-dir"
	flagConfig = "config-dir"
	flagRestic = "restic"
	flagDocker = "docker-socket"
	flagPush   = "push-socket"
)

func main() {
	restic.Reexec()
	if err := command(console.New(os.Stdout)).Run(context.Background(), os.Args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func command(c *console.CLI) *cli.Command {
	path := func(name, value, usage string) cli.Flag {
		return &cli.StringFlag{Name: name, Value: value, Usage: usage, Sources: cli.EnvVars(product.Env + env(name))}
	}
	return &cli.Command{
		Name: product.Name, Usage: "backups of this server's settings, apps and folders", Version: version,
		Flags: []cli.Flag{path(flagRun, "/var/run/"+product.Name, "the daemon's folder in memory, with its socket")},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			c.Socket = socket(cmd)
			return ctx, nil
		},
		Commands: append(c.Commands(), &cli.Command{
			Name: "serve", Usage: "run the daemon", Hidden: true,
			Flags: []cli.Flag{
				path(flagConfig, boot.Own, "the settings and the keys"),
				path(flagRestic, "/usr/local/libexec/"+product.Name+"/restic", "restic"),
				path(flagDocker, docker.Socket, "Docker's socket"),
				path(flagPush, push.Socket, "nginx's socket, for events"),
			},
			Action: func(ctx context.Context, cmd *cli.Command) error {
				ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
				defer stop()
				// syslog adds the time.
				slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
					ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
						if len(groups) == 0 && a.Key == slog.TimeKey {
							return slog.Attr{}
						}
						return a
					},
				})))
				return serve(ctx, socket(cmd), host(cmd))
			},
		}),
	}
}

// env is a flag's name as its environment variable ends.
func env(flag string) string { return strings.ToUpper(strings.ReplaceAll(flag, "-", "_")) }

func socket(cmd *cli.Command) string { return filepath.Join(cmd.String(flagRun), "api.sock") }

// host is this server.
func host(cmd *cli.Command) engine.Env {
	files, bin := folders.System{}, cmd.String(flagRestic)
	return engine.Env{
		Config: cmd.String(flagConfig), Run: cmd.String(flagRun), ResticBin: bin, Restic: restic.New(restic.Settings{Bin: bin}),
		Files: files, Array: array.New("/"), Docker: docker.New(cmd.String(flagDocker)), Virsh: run.Exec{}, Boot: boot.New(files),
		Notifier: notify.New(), Sink: push.New(cmd.String(flagPush)), Version: version,
	}
}

// serve serves the API on socket until ctx ends, and stops the run going
// before it returns.
func serve(ctx context.Context, socket string, e engine.Env) error {
	ln, err := server.Listen(socket)
	if err != nil {
		return err
	}
	d, err := engine.New(ctx, e)
	if err != nil {
		_ = ln.Close()
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	srv := &http.Server{Handler: d, ReadHeaderTimeout: 10 * time.Second}
	var bg sync.WaitGroup
	bg.Go(func() { d.Run(ctx) })
	bg.Go(func() {
		<-ctx.Done()
		closing, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(closing)
	})
	err = srv.Serve(ln)
	stop()
	bg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
