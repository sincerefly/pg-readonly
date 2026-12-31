package failure

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgconn"
	"net"
	"strings"
	"testing"
	"time"
)

func TestRedaction(t *testing.T) {
	e := From(context.Background(), &pgconn.PgError{Code: "42703", Message: "private value", Detail: "secret DSN", Position: 8}, "QUERY_FAILED")
	b, _ := json.Marshal(e)
	if strings.Contains(string(b), "private") || strings.Contains(string(b), "secret") || e.Position != 8 {
		t.Fatal(string(b))
	}
	for _, tc := range []struct {
		err  error
		code string
	}{{&net.DNSError{Name: "secret"}, "DNS_FAILED"}, {x509.UnknownAuthorityError{}, "TLS_VERIFY_FAILED"}, {&pgconn.PgError{Code: "28P01", Message: "password"}, "AUTH_FAILED"}, {&net.OpError{Op: "dial", Err: context.Canceled}, "TCP_CONNECT_FAILED"}} {
		if got := Connection(context.Background(), context.Background(), tc.err); got.Code != tc.code {
			t.Fatalf("%s: %s", tc.code, got.Code)
		}
	}
}

func TestConnectTimeout(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if f := Connection(context.Background(), ctx, context.DeadlineExceeded); f.Code != "CONNECT_TIMEOUT" || f.Exit != 4 {
		t.Fatal(f)
	}
	if f := Connection(ctx, ctx, context.DeadlineExceeded); f.Code != "TIMEOUT" {
		t.Fatal(f)
	}
}
