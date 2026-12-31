package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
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
	if out, e = Run(ctx, dsn, "SELECT x FROM public.pgro_huge", 100); e == nil || out != nil || failure.From(ctx, e, "QUERY_FAILED").Code != "PROTOCOL_MESSAGE_TOO_LARGE" {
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
	// Confirm a canceled server-side operation disappears from pg_stat_activity.
	if e = command(ctx, conn, "CREATE OR REPLACE VIEW public.pgro_slow AS SELECT 1 AS x FROM pg_catalog.pg_sleep(5)", nil); e != nil {
		t.Fatal(e)
	}
	slow, stopSlow := context.WithTimeout(ctx, 300*time.Millisecond)
	out, e = Run(slow, dsn, "SELECT x FROM public.pgro_slow /* cancel_marker */", 100)
	stopSlow()
	if e == nil || out != nil {
		t.Fatal("expected canceled slow query")
	}
	active := true
	for i := 0; i < 20; i++ {
		r, err := one(ctx, conn, "SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE pid<>pg_backend_pid() AND state='active' AND query LIKE '%cancel_marker%'", nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(r) == 1 && r[0] == "0" {
			active = false
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if active {
		t.Fatal("canceled query is still active")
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

func TestIntegrationProtocol(t *testing.T) {
	dsn := os.Getenv("PG_READONLY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires temporary TLS PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const query = "SELECT 8675309 /* wire_marker */"
	for _, bad := range []bool{false, true} {
		cfg, e := config.Parse(dsn)
		if e != nil {
			t.Fatal(e)
		}
		if bad {
			cfg.RuntimeParams["search_path"] = "public"
		}
		c, e := pgconn.ConnectConfig(ctx, cfg)
		if e != nil {
			t.Fatal("fixture connect failed")
		}
		var trace bytes.Buffer
		c.Frontend().Trace(&trace, pgproto3.TracerOptions{SuppressTimestamps: true, RegressMode: true})
		out, e := execute(ctx, c, query, 10)
		if bad {
			if e == nil || out != nil || strings.Contains(trace.String(), "wire_marker") {
				t.Fatal("query sent without verified settings")
			}
			continue
		}
		if e != nil || !strings.Contains(string(out), "8675309") {
			t.Fatalf("wire query: %v", e)
		}
		log := trace.String()
		found := false
		for _, line := range strings.Split(log, "\n") {
			if strings.Contains(line, "wire_marker") {
				if !strings.Contains(line, "Parse") || !strings.Contains(line, query) {
					t.Fatal("unexpected user SQL protocol")
				}
				found = true
			}
			// The synthetic test never needs a simple Query message.
			if strings.Contains(line, "\tQuery\t") {
				t.Fatal("unexpected simple query")
			}
		}
		if !found {
			t.Fatal("did not observe exact Parse SQL")
		}
	}
}
