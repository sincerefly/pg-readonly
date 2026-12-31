package executor

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sincerefly/pg-readonly/internal/config"
	"github.com/sincerefly/pg-readonly/internal/failure"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIntegration(t *testing.T) {
	dsn := os.Getenv("PG_READONLY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires temporary TLS PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg, e := config.Parse(dsn)
	if e != nil {
		t.Fatal(e)
	}
	conn, e := pgconn.ConnectConfig(ctx, cfg)
	if e != nil {
		t.Fatal("fixture connect failed")
	}
	defer conn.Close(ctx)
	for _, sql := range []string{"CREATE TABLE IF NOT EXISTS public.pgro_test (id bigint)", "TRUNCATE public.pgro_test", "INSERT INTO public.pgro_test VALUES (42)", "BEGIN READ ONLY"} {
		if e = command(ctx, conn, sql, nil); e != nil {
			t.Fatal(e)
		}
	}
	if e = command(ctx, conn, "INSERT INTO public.pgro_test VALUES (99)", nil); e == nil {
		t.Fatal("read-only did not reject write")
	}
	if e = command(ctx, conn, "ROLLBACK", nil); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ sql, contains string }{
		{"SELECT id, NULL AS n FROM public.pgro_test", "\"42\",null"},
		{"SELECT id FROM public.pgro_test WHERE false", "\"rows\":[]"},
		{"WITH x AS (SELECT id FROM public.pgro_test) SELECT count(*) FROM x", "\"1\""},
		{"SELECT '中文' AS x, 'null' AS x", "中文"},
	} {
		out, e := Run(ctx, dsn, tc.sql, 100)
		if e != nil || !json.Valid(out) || !strings.Contains(string(out), tc.contains) {
			t.Fatalf("%s: %v %s", tc.sql, e, out)
		}
	}
	out, e := Run(ctx, dsn, "SELECT 1 UNION ALL SELECT 2", 1)
	if e == nil || out != nil {
		t.Fatal("expected row limit")
	}
	if failure.From(ctx, e, "QUERY_FAILED").Code != "ROW_LIMIT_EXCEEDED" {
		t.Fatal(e)
	}

	// Server-side write protection must leave the fixture unchanged.
	out, e = Run(ctx, dsn, "SELECT count(*) FROM public.pgro_test", 100)
	if e != nil || !strings.Contains(string(out), "\"1\"") {
		t.Fatalf("fixture changed: %v", e)
	}
	for _, tc := range []struct{ sql, code string }{
		{"SELECT 1/0", "QUERY_FAILED"},
		{"SELECT 1 UNION ALL SELECT 2", "ROW_LIMIT_EXCEEDED"},
	} {
		out, e := Run(ctx, dsn, tc.sql, 1)
		if e == nil || out != nil || failure.From(ctx, e, "QUERY_FAILED").Code != tc.code {
			t.Fatalf("%s: %v", tc.code, e)
		}
	}
	// A trusted fixture permits a server-side expensive expression through a view.
	if e = command(ctx, conn, "CREATE OR REPLACE VIEW public.pgro_large AS SELECT repeat('x', 9000000) AS x", nil); e != nil {
		t.Fatal(e)
	}
	if out, e = Run(ctx, dsn, "SELECT x FROM public.pgro_large", 100); e == nil || out != nil || failure.From(ctx, e, "QUERY_FAILED").Code != "RESULT_TOO_LARGE" {
		t.Fatalf("large result: %v", e)
	}
	if e = command(ctx, conn, "CREATE OR REPLACE VIEW public.pgro_huge AS SELECT repeat('x', 20000000) AS x", nil); e != nil {
		t.Fatal(e)
	}
	if out, e = Run(ctx, dsn, "SELECT x FROM public.pgro_huge", 100); e == nil || out != nil {
		t.Fatal("expected wire limit")
	}
	if e = command(ctx, conn, "BEGIN", nil); e != nil {
		t.Fatal(e)
	}
	if e = command(ctx, conn, "LOCK TABLE public.pgro_test IN ACCESS EXCLUSIVE MODE", nil); e != nil {
		t.Fatal(e)
	}
	locked, stop := context.WithTimeout(ctx, 250*time.Millisecond)
	out, e = Run(locked, dsn, "SELECT * FROM public.pgro_test", 100)
	stop()
	if e == nil || out != nil {
		t.Fatal("expected lock timeout")
	}
	if e = command(ctx, conn, "ROLLBACK", nil); e != nil {
		t.Fatal(e)
	}
	// Verify mismatched hostname and untrusted CA fail before SQL.
	u, e := url.Parse(dsn)
	if e != nil {
		t.Fatal(e)
	}
	originalHost := u.Host
	u.Host = "127.0.0.1:" + u.Port()
	if out, e = Run(ctx, u.String(), "SELECT 1", 100); e == nil || out != nil {
		t.Fatal("expected TLS hostname failure")
	}
	u.Host = originalHost
	q := u.Query()
	q.Set("sslrootcert", filepath.Join(t.TempDir(), "missing-ca.crt"))
	u.RawQuery = q.Encode()
	if out, e = Run(ctx, u.String(), "SELECT 1", 100); e == nil || out != nil {
		t.Fatal("expected CA failure")
	}
}
