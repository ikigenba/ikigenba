// Command scheduler lets visitors schedule a video call with the owner.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // every zone a browser reports loads on a host with no zone files

	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/appkit/version"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/pages"
)

func main() {
	display := version.Read().String()
	ctx, cancel := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		if s := <-signals; s == syscall.SIGTERM {
			cancel(errors.New("SIGTERM"))
		} else {
			cancel(errors.New("SIGINT"))
		}
	}()
	os.Exit(cli.Run(ctx, cli.Process{
		Args: os.Args[1:], LookupEnv: os.LookupEnv, Unsetenv: os.Unsetenv, Pid: os.Getpid(),
		Stdout: os.Stdout, Stderr: os.Stderr, Version: display, Inherit: inherit,
		Now: time.Now, Rand: rand.Reader,
		MCP: func(w *telemetry.Writer) *mcp.Server {
			return mcp.NewServer(mcp.ServerConfig{Name: pages.ServiceName, Version: display, Telemetry: w})
		},
	}))
}

func inherit(fd uintptr) (net.Listener, error) {
	f := os.NewFile(fd, "inherited-listener")
	defer func() { _ = f.Close() }()
	return net.FileListener(f)
}
