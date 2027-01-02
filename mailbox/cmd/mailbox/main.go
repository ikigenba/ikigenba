// Command mailbox keeps a mailbox for each session of an agent or a person.
package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/version"
	"github.com/ikigenba/ikigenba/mailbox/internal/cli"
	"github.com/ikigenba/ikigenba/mailbox/internal/pages"
)

func main() {
	id := version.Read()
	os.Exit(cli.Run(stopped(), cli.Process{
		Args:      os.Args[1:],
		LookupEnv: os.LookupEnv,
		Unsetenv:  os.Unsetenv,
		Pid:       os.Getpid(),
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
		Version:   id.String(),
		Banner:    page.New(pages.ServiceName, id).Banner,
	}))
}

// stopped is done once SIGTERM or SIGINT arrives, for the cause of that name.
func stopped() context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		name := "SIGTERM"
		if <-signals == syscall.SIGINT {
			name = "SIGINT"
		}
		cancel(errors.New(name))
	}()
	return ctx
}
