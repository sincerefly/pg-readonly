package policy

import "testing"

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
	}
	denied := []string{
		"", "SELECT 1; DELETE FROM public.t", "DELETE FROM public.t", "SELECT * INTO public.t FROM public.a",
		"WITH x AS (DELETE FROM public.t RETURNING *) SELECT * FROM x",
		"SELECT * FROM public.t FOR UPDATE", "SELECT * FROM t", "SELECT pg_sleep(1)",
		"SELECT public.lower('a')", "SELECT 1 OPERATOR(public.+) 2", "SELECT 1::public.custom",
		"SELECT * FROM generate_series(1,10)", "WITH RECURSIVE x AS (SELECT 1) SELECT * FROM x",
		"SELECT (WITH x AS (SELECT 1) SELECT * FROM x) FROM x",
		"WITH x AS (SELECT * FROM y), y AS (SELECT 1) SELECT * FROM x",
		"SELECT 1 ORDER BY 1 USING OPERATOR(public.<)", "SELECT count(*) OVER () FROM public.t",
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
	f.Fuzz(func(t *testing.T, s string) { _ = Validate(s) })
}
