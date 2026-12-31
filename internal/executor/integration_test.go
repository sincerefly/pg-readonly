package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/sincerefly/pg-readonly/internal/config"
	"github.com/sincerefly/pg-readonly/internal/failure"
	"github.com/sincerefly/pg-readonly/internal/policy"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	app, err := one(ctx, conn, "SELECT pg_catalog.current_setting('application_name')", nil)
	if err != nil || len(app) != 1 || app[0] != "pg-readonly/dev" {
		t.Fatal("missing application_name")
	}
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
		{"SELECT to_char(now(),'YYYY'), date_part('year',now()), substring('abc' from 1 for 2), replace('ab','a','c'), concat('a','b'), floor(1.5), jsonb_array_length('[1]'::jsonb)", "ab"},
		{"SELECT 'aaa' ~ 'a', ARRAY[1,2], (1,2)<(2,3), 'a%' LIKE 'a!%' ESCAPE '!'", "{1,2}"},
		{"SELECT row_number() OVER (ORDER BY id), sum(id) OVER () FROM public.pgro_test", "42"},
		{"VALUES (1,2),(3,4)", "3"},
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
		syncs := 0
		for _, line := range strings.Split(log, "\n") {
			if !found && strings.HasPrefix(line, "F\tSync\t") {
				syncs++
			}
			if strings.Contains(line, "wire_marker") {
				if !strings.Contains(line, "Parse") || !strings.Contains(line, query) {
					t.Fatal("unexpected user SQL protocol")
				}
				if syncs != 2 {
					t.Fatalf("expected 2 initialization Sync messages before user SQL, got %d", syncs)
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

func TestIntegrationCompositeCatalog(t *testing.T) {
	dsn := os.Getenv("PG_READONLY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires temporary TLS PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg, e := config.Parse(dsn)
	if e != nil {
		t.Fatal(e)
	}
	c, e := pgconn.ConnectConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close(ctx)
	r := c.ExecParams(ctx, `SELECT DISTINCT proname FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace JOIN pg_catalog.pg_type t ON t.oid=p.proargtypes[0] WHERE n.nspname='pg_catalog' AND p.pronargs>=1 AND p.pronargs-p.pronargdefaults<=1 AND (t.typtype='c' OR t.typname IN ('record','any','anyelement','anynonarray','anycompatible','anycompatiblenonarray'))`, nil, nil, nil, nil)
	allowed := map[string]bool{}
	for _, n := range policy.FunctionNames() {
		allowed[n] = true
	}
	for r.NextRow() {
		n := string(r.Values()[0])
		if !allowed[n] && policy.Validate("SELECT t."+n+" FROM public.t t") == nil {
			t.Errorf("unblocked whole-row function: %s", n)
		}
	}
	if _, e = r.Close(); e != nil {
		t.Fatal(e)
	}
}

type closeErrorConn struct{ net.Conn }

func (c closeErrorConn) Close() error { _ = c.Conn.Close(); return errors.New("fixture close failure") }
func TestIntegrationCleanup(t *testing.T) {
	dsn := os.Getenv("PG_READONLY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires temporary TLS PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, sql := range []string{"SELECT 42", "SELECT 1/0"} {
		cfg, e := config.Parse(dsn)
		if e != nil {
			t.Fatal(e)
		}
		var dials atomic.Int32
		dial := cfg.DialFunc
		cfg.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
			c, e := dial(ctx, network, address)
			if e != nil {
				return nil, e
			}
			dials.Add(1)
			return closeErrorConn{c}, nil
		}
		c, e := pgconn.ConnectConfig(ctx, cfg)
		if e != nil {
			t.Fatal("fixture connect failed")
		}
		out, e := execute(ctx, c, sql, 10)
		if sql == "SELECT 42" && (e != nil || !strings.Contains(string(out), "42")) {
			t.Fatalf("completed result discarded: %v", e)
		}
		if sql == "SELECT 1/0" && (e == nil || out != nil) {
			t.Fatal("database error was not propagated")
		}
		if dials.Load() != 1 {
			t.Fatalf("idle connection opened %d sockets", dials.Load())
		}
	}
}

func TestIntegrationTruncate(t *testing.T) {
	dsn := os.Getenv("PG_READONLY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires temporary TLS PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg, e := config.Parse(dsn)
	if e != nil {
		t.Fatal(e)
	}
	admin, e := pgconn.ConnectConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer admin.Close(ctx)
	// Enough data to flush early rows before a deliberately slow tail.
	if e = command(ctx, admin, "CREATE OR REPLACE VIEW public.pgro_stream AS SELECT i, repeat('x',4096) AS payload FROM generate_series(1,300) i WHERE CASE WHEN i > 256 THEN pg_sleep(5) IS NOT NULL ELSE true END", nil); e != nil {
		t.Fatal(e)
	}
	queryCtx, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	conn, e := pgconn.ConnectConfig(queryCtx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	var trace bytes.Buffer
	conn.Frontend().Trace(&trace, pgproto3.TracerOptions{SuppressTimestamps: true, RegressMode: true})
	out, e := executeOptions(queryCtx, conn, "SELECT i, payload FROM public.pgro_stream /* truncate_marker */", Options{MaxRows: 1, Truncate: true})
	if e != nil || !json.Valid(out) || !strings.Contains(string(out), `"truncated":true`) || !conn.IsClosed() {
		t.Fatalf("early truncation failed: %v", e)
	}
	log := trace.String()
	marker := strings.Index(log, "truncate_marker")
	if marker < 0 || strings.Count(log[marker:], "\tDataRow\t") != 2 {
		t.Fatal("must read exactly two DataRow messages for max-rows=1")
	}
	for i := 0; i < 40; i++ {
		r, err := one(ctx, admin, "SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE pid<>pg_backend_pid() AND state='active' AND query LIKE '%truncate_marker%'", nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(r) == 1 && r[0] == "0" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("truncated server query is still active")
}
