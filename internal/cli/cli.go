package cli

import (
	"context"
	"encoding/json"
	"flag"
	"github.com/sincerefly/pg-readonly/internal/executor"
	"github.com/sincerefly/pg-readonly/internal/failure"
	"github.com/sincerefly/pg-readonly/internal/policy"
	"github.com/sincerefly/pg-readonly/internal/result"
	"io"
	"time"
)

var Version = "dev"
var Commit = "unknown"

const maxTimeout = 30 * time.Second

func Run(parent context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, dsn string) int {
	fail := func(e *failure.Error) int {
		_ = json.NewEncoder(stderr).Encode(struct {
			Error *failure.Error `json:"error"`
		}{e})
		return e.Exit
	}
	usage := func() int {
		return fail(failure.New(2, "INVALID_USAGE", "Use pg-readonly query [--timeout 10s] [--max-rows 100] with SQL on stdin."))
	}
	if len(args) == 1 && args[0] == "--version" {
		if err := json.NewEncoder(stdout).Encode(map[string]string{"version": Version, "commit": Commit, "policy": "1"}); err != nil {
			return fail(failure.New(1, "OUTPUT_IO_FAILED", "Could not write output."))
		}
		return 0
	}
	if len(args) == 0 || args[0] != "query" {
		return usage()
	}
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	timeout := fs.Duration("timeout", maxTimeout, "request deadline")
	maxRows := fs.Int("max-rows", result.MaxRows, "maximum rows")
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *timeout <= 0 || *timeout > maxTimeout || *maxRows < 1 || *maxRows > result.MaxRows {
		return usage()
	}
	ctx, cancel := context.WithTimeout(parent, *timeout)
	defer cancel()
	type readResult struct {
		data []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() { d, e := io.ReadAll(io.LimitReader(stdin, policy.MaxInput+1)); ch <- readResult{d, e} }()
	var data []byte
	select {
	case <-ctx.Done():
		return fail(failure.From(ctx, ctx.Err(), "QUERY_FAILED"))
	case r := <-ch:
		if r.err != nil {
			return fail(failure.From(ctx, r.err, "INPUT_IO_FAILED"))
		}
		data = r.data
	}
	if len(data) > policy.MaxInput {
		e := failure.New(4, "INPUT_TOO_LARGE", "SQL input exceeds limit.")
		e.Limit = policy.MaxInput
		return fail(e)
	}
	out, err := executor.Run(ctx, dsn, string(data), *maxRows)
	if err != nil {
		return fail(failure.From(ctx, err, "QUERY_FAILED"))
	}
	if ctx.Err() != nil {
		return fail(failure.From(ctx, ctx.Err(), "QUERY_FAILED"))
	}
	written := make(chan error, 1)
	go func() {
		n, e := stdout.Write(out)
		if e == nil && n != len(out) {
			e = io.ErrShortWrite
		}
		written <- e
	}()
	select {
	case <-ctx.Done():
		return fail(failure.From(ctx, ctx.Err(), "OUTPUT_IO_FAILED"))
	case err = <-written:
		if err != nil {
			return fail(failure.From(ctx, err, "OUTPUT_IO_FAILED"))
		}
	}
	return 0
}
