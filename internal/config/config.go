// Package config accepts only explicit URL DSNs. Parse is intended for a
// single-command process before starting any background database work.
package config

import (
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sincerefly/pg-readonly/internal/failure"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const MaxMessage = 16 * 1024 * 1024

var Fixed = map[string]string{
	"client_encoding": "UTF8", "standard_conforming_strings": "on",
	"search_path": "pg_catalog", "TimeZone": "UTC", "DateStyle": "ISO, YMD",
	"IntervalStyle": "iso_8601", "bytea_output": "hex", "extra_float_digits": "3",
}

func invalid() error {
	return failure.New(2, "INVALID_CONFIG", "Provide an explicit PostgreSQL URL with host, database, username, password and verify-full TLS.")
}
func Parse(raw string) (*pgconn.Config, error) { return ParseVersion(raw, "dev") }
func ParseVersion(raw, version string) (*pgconn.Config, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.User == nil || u.Fragment != "" || u.Opaque != "" {
		return nil, invalid()
	}
	host := u.Hostname()
	user := u.User.Username()
	pw, ok := u.User.Password()
	db := strings.TrimPrefix(u.Path, "/")
	if !ok || pw == "" || user == "" || db == "" || strings.Contains(db, "/") || host == "" || strings.ContainsAny(host, ",/\\%") || strings.IndexFunc(host, unicode.IsSpace) >= 0 {
		return nil, invalid()
	}
	for _, v := range []string{host, user, pw, db} {
		if strings.ContainsRune(v, 0) {
			return nil, invalid()
		}
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	p, e := strconv.ParseUint(port, 10, 16)
	if e != nil || p == 0 {
		return nil, invalid()
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return nil, invalid()
	}
	for k, v := range q {
		if len(v) != 1 || (k != "sslmode" && k != "sslrootcert") || v[0] == "" || strings.ContainsRune(v[0], 0) {
			return nil, invalid()
		}
	}
	if v := q.Get("sslmode"); v != "" && v != "verify-full" {
		return nil, invalid()
	}
	ca := q.Get("sslrootcert")
	if ca == "" {
		ca = "system"
	}
	q = url.Values{"sslmode": {"verify-full"}, "sslrootcert": {ca}, "sslcertmode": {"disable"}, "passfile": {""}, "sslcert": {""}, "sslkey": {""}}
	clean := url.URL{Scheme: "postgresql", User: url.UserPassword(user, pw), Host: net.JoinHostPort(host, port), Path: "/" + db, RawQuery: q.Encode()}
	// pgx defaultSettings stats HOME-derived files even when a DSN overrides
	// those defaults. Temporarily remove HOME and all PG variables in this CLI.
	saved := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if k == "HOME" || strings.HasPrefix(k, "PG") {
			saved[k] = v
			if os.Unsetenv(k) != nil {
				return nil, invalid()
			}
		}
	}
	defer func() {
		for k, v := range saved {
			_ = os.Setenv(k, v)
		}
	}()
	cfg, err := pgconn.ParseConfig(clean.String())
	if err != nil {
		if ca != "system" {
			return nil, failure.New(2, "TLS_CONFIG_FAILED", "Could not load the explicit TLS trust configuration.")
		}
		return nil, invalid()
	}
	if cfg.Host != host || cfg.Port != uint16(p) || cfg.User != user || cfg.Database != db || cfg.Password != pw || len(cfg.Fallbacks) != 0 || cfg.TLSConfig == nil || cfg.TLSConfig.InsecureSkipVerify || cfg.TLSConfig.ServerName != host {
		return nil, invalid()
	}
	cfg.ConnectTimeout = 5 * time.Second
	cfg.MaxProtocolMessageBodyLen = MaxMessage
	cfg.RuntimeParams = map[string]string{}
	for k, v := range Fixed {
		cfg.RuntimeParams[k] = v
	}
	cfg.RuntimeParams["application_name"] = "pg-readonly/" + version
	// Avoid startup settings which could weaken role/database timeout defaults.
	return cfg, nil
}
