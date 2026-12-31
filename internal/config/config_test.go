package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if e := os.MkdirAll(filepath.Join(home, ".postgresql"), 0700); e != nil {
		t.Fatal(e)
	}
	for _, n := range []string{".pgpass", ".pg_service.conf", ".postgresql/root.crt", ".postgresql/postgresql.crt", ".postgresql/postgresql.key"} {
		if e := os.WriteFile(filepath.Join(home, n), []byte("sentinel"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for k, v := range map[string]string{"PGHOST": "evil.invalid", "PGPORT": "7777", "PGDATABASE": "bad", "PGUSER": "bad", "PGPASSWORD": "bad", "PGOPTIONS": "-c search_path=evil", "PGSERVICE": "bad", "PGSERVICEFILE": filepath.Join(home, ".pg_service.conf"), "PGPASSFILE": filepath.Join(home, ".pgpass"), "PGSSLMODE": "disable", "PGSSLROOTCERT": filepath.Join(home, ".postgresql/root.crt")} {
		t.Setenv(k, v)
	}
	cfg, e := Parse("postgresql://alice:p%40ss@localhost/demo")
	if e != nil {
		t.Fatal(e)
	}
	if cfg.Host != "localhost" || cfg.Port != 5432 || cfg.User != "alice" || cfg.Password != "p@ss" || cfg.Database != "demo" || cfg.TLSConfig.InsecureSkipVerify || len(cfg.Fallbacks) != 0 || cfg.RuntimeParams["search_path"] != "pg_catalog" {
		t.Fatal("unsafe config")
	}
	if os.Getenv("HOME") != home || os.Getenv("PGHOST") != "evil.invalid" {
		t.Fatal("env not restored")
	}
}
func TestReject(t *testing.T) {
	for _, s := range []string{"", "postgres://alice@localhost/db", "postgres://alice:x@localhost/", "postgres://alice:x@localhost/db?sslmode=disable", "postgres://alice:x@localhost/db?options=-c", "postgres://alice:x@a,b/db", "postgres://alice:x@localhost/db?sslrootcert=/missing", "postgres://alice:x@localhost/db?sslmode=verify-full&sslmode=verify-full"} {
		if _, e := Parse(s); e == nil {
			t.Errorf("accepted invalid DSN")
		}
	}
}
