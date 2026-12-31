package policy

import (
	"errors"
	pg "github.com/pganalyze/pg_query_go/v6"
	"github.com/sincerefly/pg-readonly/internal/failure"
	"google.golang.org/protobuf/reflect/protoreflect"
	"strings"
	"testing"
)

func TestPolicy(t *testing.T) {
	allowed := []string{
		"SELECT 1; -- ok", "SELECT ';' AS x, NULL, true", "SELECT count(*) FROM public.orders",
		"SELECT a.id,b.id FROM public.a a JOIN public.b b ON a.id=b.id WHERE a.id IN (1,2) ORDER BY a.id LIMIT 10",
		"WITH first AS (SELECT 1 AS x), second AS (SELECT x FROM first) SELECT * FROM second",
		"SELECT (SELECT max(id) FROM public.a), CASE WHEN true THEN 1 ELSE 2 END",
		"SELECT coalesce(NULL, 1), '2020-01-01'::date, pg_catalog.lower('A')",
		"SELECT DISTINCT a FROM public.t WHERE a BETWEEN 1 AND 3",
		"SELECT a FROM public.t WHERE EXISTS (SELECT 1 FROM public.u)",
		"SELECT a FROM public.t UNION ALL SELECT a FROM public.u",
		"SELECT to_char(now(),'YYYY'),date_part('year',now()),substring('abc' from 1 for 2),replace('ab','a','c'),concat('a','b'),floor(1.5),jsonb_array_length('[1]'::jsonb)",
		"SELECT string_agg('a',','), count(*) OVER () FROM public.t",
		"SELECT row_number() OVER (ORDER BY a), sum(a) OVER (PARTITION BY b ORDER BY a ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) FROM public.t",
		"SELECT 'aaa' ~ 'a', ARRAY[1,2], (1,2)<(2,3), 'a%' LIKE 'a!%' ESCAPE '!'",
		"VALUES (1,2),(3,4)",
		"SELECT " + strings.Repeat("1+", 70) + "1",
	}
	denied := []string{
		"", "SELECT 1; DELETE FROM public.t", "DELETE FROM public.t", "SELECT * INTO public.t FROM public.a",
		"WITH x AS (DELETE FROM public.t RETURNING *) SELECT * FROM x",
		"SELECT * FROM public.t FOR UPDATE", "SELECT * FROM t", "SELECT pg_sleep(1)",
		"SELECT public.lower('a')", "SELECT 1 OPERATOR(public.+) 2", "SELECT 1::public.custom",
		"SELECT * FROM generate_series(1,10)", "WITH RECURSIVE x AS (SELECT 1) SELECT * FROM x",
		"SELECT (WITH x AS (SELECT 1) SELECT * FROM x) FROM x",
		"WITH x AS (SELECT * FROM y), y AS (SELECT 1) SELECT * FROM x",
		"SELECT 1 ORDER BY 1 USING OPERATOR(public.<)", "SELECT pg_sleep(1) OVER ()",
		"SELECT t.row_to_json,t.pg_column_size FROM public.t t",
		"SELECT t.pg_restore_attribute_stats FROM public.t t",
		"SELECT * FROM pg_catalog.pg_authid", "SELECT * FROM pg_catalog.pg_stat_activity",
		"SELECT * FROM pg_catalog.pg_stats", "SELECT * FROM pg_catalog.pg_hba_file_rules",
		"SELECT * FROM pg_catalog.pg_statistic", "SELECT * FROM pg_catalog.pg_largeobject",
		"SELECT repeat('a',100)", "SELECT lpad('a',100)", "SELECT lower(pg_sleep(1)::text)",
		"SELECT ARRAY[pg_sleep(1)]", "VALUES (pg_sleep(1))",
		"SELECT count(*) OVER (ORDER BY pg_sleep(1))",

		"EXPLAIN SELECT 1", "SET transaction_read_only=off", "SELECT set_config('transaction_read_only','off',false)",
		"SELECT 1 WHERE EXISTS (SELECT pg_advisory_lock(1))", "SELECT 1\x00",
	}
	for _, s := range allowed {
		if e := Validate(s); e != nil {
			t.Errorf("rejected %q: %v", s, e)
		}
	}
	for _, s := range denied {
		if e := Validate(s); e == nil {
			t.Errorf("allowed %q", s)
		}
	}
}
func FuzzValidate(f *testing.F) {
	for _, s := range []string{"SELECT 1", "WITH x AS (SELECT 1) SELECT * FROM x", "SELECT 1; DROP TABLE t", "SELECT pg_sleep(1)"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if Validate(s) != nil {
			return
		}
		tree, e := pg.Parse(s)
		if e != nil || len(tree.Stmts) != 1 || tree.Stmts[0].Stmt.GetSelectStmt() == nil {
			t.Fatal("accepted non-select")
		}
		var inspect func(protoreflect.Message)
		inspect = func(m protoreflect.Message) {
			switch x := m.Interface().(type) {
			case *pg.SelectStmt:
				if x.IntoClause != nil || len(x.LockingClause) > 0 {
					t.Fatal("accepted write or lock")
				}
			case *pg.FuncCall:
				n, ok := names(x.Funcname)
				if !ok || !member(n, Functions) {
					t.Fatal("accepted unknown function")
				}
			case *pg.InsertStmt, *pg.UpdateStmt, *pg.DeleteStmt, *pg.MergeStmt:
				t.Fatal("accepted nested write")
			}
			m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
				if f.Kind() == protoreflect.MessageKind {
					if f.IsList() {
						for i := 0; i < v.List().Len(); i++ {
							inspect(v.List().Get(i).Message())
						}
					} else {
						inspect(v.Message())
					}
				}
				return true
			})
		}
		inspect(tree.Stmts[0].Stmt.ProtoReflect())
	})
}

func TestDiagnostic(t *testing.T) {
	for _, tc := range []struct{ sql, code, name string }{
		{"SELECT 1 +", "INVALID_SQL", ""},
		{"SELECT * FROM small", "SCHEMA_REQUIRED", "small"},
		{"SELECT * FROM pg_catalog.pg_stats", "SENSITIVE_CATALOG", "pg_stats"},
		{"SELECT '中文', pg_sleep(1)", "UNSUPPORTED_FUNCTION", "pg_sleep"},
	} {
		var f *failure.Error
		if !errors.As(Validate(tc.sql), &f) || f.Code != tc.code || f.Name != tc.name || f.Position == 0 {
			t.Fatalf("missing diagnostic: %+v", f)
		}
	}
}

func TestIdentifierAt(t *testing.T) {
	for _, tc := range []struct{ sql, at, want string }{
		{"SELECT * FROM public.missing", "public", "public.missing"},
		{"SELECT s.nope FROM public.small s", "s.nope", "s.nope"},
		{"SELECT s.nope FROM public.small s", "nope", "s.nope"},
		{"SELECT '中文', s . nope FROM public.t s", "s . nope", "s.nope"},
		{"SELECT s./* private comment */user FROM public.t s", "s.", "s.user"},
		{`SELECT "表" . "列名" FROM public.t`, `"表"`, `"表"."列名"`},
		{"SELECT 'secret'", "'secret'", ""},
		{"SELECT " + strings.Repeat("a", 129), strings.Repeat("a", 129), ""},
	} {
		position := len([]rune(tc.sql[:strings.Index(tc.sql, tc.at)])) + 1
		if got := IdentifierAt(tc.sql, position); got != tc.want {
			t.Errorf("%q at %q: got %q want %q", tc.sql, tc.at, got, tc.want)
		}
	}
}
