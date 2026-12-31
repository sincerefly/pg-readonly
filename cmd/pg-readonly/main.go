package main

import (
	"context"
	"github.com/sincerefly/pg-readonly/internal/cli"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv("PG_READONLY_DSN"))
	stop()
	os.Exit(code)
}
