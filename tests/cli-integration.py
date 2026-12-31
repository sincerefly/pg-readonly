"""Exercise the built CLI against the existing temporary TLS PostgreSQL fixture."""
import json
import os
import subprocess
import sys

binary = sys.argv[1]
env = dict(os.environ, PG_READONLY_DSN=os.environ["PG_READONLY_TEST_DSN"])


def query(sql, *args):
    return subprocess.run(
        [binary, "query", *args],
        input=sql.encode("utf-8"),
        capture_output=True,
        env=env,
        timeout=35,
    )


success = query("SELECT 42::bigint AS id, NULL::text AS missing, '中文'::text AS label")
assert success.returncode == 0, f"unexpected success-query exit {success.returncode}"
assert success.stderr == b"", "success query wrote stderr"
assert json.loads(success.stdout) == {
    "columns": [
        {"name": "id", "type_oid": 20},
        {"name": "missing", "type_oid": 25},
        {"name": "label", "type_oid": 25},
    ],
    "rows": [["42", None, "中文"]],
}, "unexpected JSON result"

failed = query("SELECT 1 / 0")
assert failed.returncode == 1, f"unexpected database-error exit {failed.returncode}"
assert failed.stdout == b"", "database error wrote stdout"
error = json.loads(failed.stderr)["error"]
assert error["code"] == "QUERY_FAILED" and error["sqlstate"] == "22012", "unexpected database error"

limited = query("SELECT 1 UNION ALL SELECT 2", "--max-rows", "1")
assert limited.returncode == 4, f"unexpected row-limit exit {limited.returncode}"
assert limited.stdout == b"", "row limit wrote partial stdout"
assert json.loads(limited.stderr)["error"]["code"] == "ROW_LIMIT_EXCEEDED"

print("CLI integration passed: exact JSON, database error, and row-limit failure")

truncated = query("SELECT 1 UNION ALL SELECT 2", "--max-rows", "1", "--truncate")
assert truncated.returncode == 0 and truncated.stderr == b""
assert json.loads(truncated.stdout)["truncated"] is True
assert len(json.loads(truncated.stdout)["rows"]) == 1
bad = query("SELECT nonexistent FROM public.pgro_test")
assert bad.returncode == 1 and bad.stdout == b""
err = json.loads(bad.stderr)["error"]
assert err["sqlstate"] == "42703" and err["position"] > 0 and err["name"] == "nonexistent"
app = query("SELECT application_name FROM pg_catalog.pg_stat_activity")
assert app.returncode == 3 and app.stdout == b""
print("CLI diagnostic and truncation tests passed")

late = query("SELECT 10 / id FROM (VALUES (1),(0)) AS t(id)", "--max-rows", "1", "--truncate")
assert late.returncode == 1 and late.stdout == b""

# An error before observing an extra valid row must remain a failure.
assert json.loads(late.stderr)["error"]["sqlstate"] == "22012"

# An error after the extra row is not observed by early truncation.
after = query("SELECT 10 / id FROM (VALUES (1),(2),(0)) AS t(id)", "--max-rows", "1", "--truncate")
assert after.returncode == 0 and after.stderr == b""
assert json.loads(after.stdout)["rows"] == [["10"]]
assert json.loads(after.stdout)["truncated"] is True
exact = query("SELECT 1", "--max-rows", "1", "--truncate")
assert exact.returncode == 0 and "truncated" not in json.loads(exact.stdout)
empty = query("SELECT 1 WHERE false", "--max-rows", "1", "--truncate")
assert empty.returncode == 0 and json.loads(empty.stdout)["rows"] == []
assert "truncated" not in json.loads(empty.stdout)
for sql, state, name in [
    ("SELECT * FROM public.missing", "42P01", "public.missing"),
    ("SELECT s.nope FROM public.pgro_test s", "42703", "s.nope"),
    ('SELECT s."不存在" FROM public.pgro_test s', "42703", 's."不存在"'),
]:
    result = query(sql)
    assert result.returncode == 1 and not result.stdout
    error = json.loads(result.stderr)["error"]
    assert error["sqlstate"] == state and error["name"] == name, error
schema = query("SELECT * FROM pgro_test")
assert schema.returncode == 3 and not schema.stdout
error = json.loads(schema.stderr)["error"]
assert error["code"] == "SCHEMA_REQUIRED" and error["name"] == "pgro_test"
for relation in ("pg_stats", "pg_hba_file_rules", "pg_statistic", "pg_largeobject"):
    blocked = query(f"SELECT * FROM pg_catalog.{relation}")
    assert blocked.returncode == 3 and not blocked.stdout
    assert json.loads(blocked.stderr)["error"]["code"] == "SENSITIVE_CATALOG"
