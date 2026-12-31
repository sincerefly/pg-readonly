package executor

import (
	"context"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sincerefly/pg-readonly/internal/config"
	"github.com/sincerefly/pg-readonly/internal/failure"
	"github.com/sincerefly/pg-readonly/internal/policy"
	"github.com/sincerefly/pg-readonly/internal/result"
	"strconv"
	"time"
)

const cleanupBudget = 2 * time.Second

func Run(ctx context.Context, dsn, sql string, maxRows int) ([]byte, error) {
	if err := policy.Validate(sql); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cfg, err := config.Parse(dsn)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cc, cancel := context.WithTimeout(ctx, 5*time.Second)
	conn, err := pgconn.ConnectConfig(cc, cfg)
	if err != nil {
		f := failure.From(cc, err, "CONNECTION_FAILED")
		cancel()
		return nil, f
	}
	cancel()
	return execute(ctx, conn, sql, maxRows)
}

// execute is called only after policy validation and connection configuration.
func execute(ctx context.Context, conn *pgconn.PgConn, sql string, maxRows int) ([]byte, error) {
	var err error
	finished := false
	defer func() {
		if !finished {
			abort(conn)
		}
	}()
	if conn.ConnectionInfo().TLS == nil {
		return nil, unconfirmed()
	}
	if err = initialize(ctx, conn); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if conn.TxStatus() != 'T' {
		return nil, unconfirmed()
	}
	r := conn.ExecParams(ctx, sql, nil, nil, nil, nil)
	// Field descriptions may be populated only after the first NextRow.
	hasRow := r.NextRow()
	fields := r.FieldDescriptions()
	b, err := result.New(fields, maxRows, result.MaxBytes)
	if err != nil {
		return nil, err
	}
	for hasRow {
		if err = b.Row(r.Values()); err != nil {
			return nil, err
		}
		hasRow = r.NextRow()
	}
	if _, err = r.Close(); err != nil {
		return nil, err
	}
	if conn.TxStatus() != 'T' {
		return nil, unconfirmed()
	}
	if err = command(ctx, conn, "ROLLBACK", nil); err != nil {
		return nil, err
	}
	if conn.TxStatus() != 'I' {
		return nil, unconfirmed()
	}
	clean, cancelClean := context.WithTimeout(context.Background(), cleanupBudget)
	defer cancelClean()
	if err = conn.Close(clean); err != nil {
		return nil, err
	}
	finished = true
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return b.Finish(), nil
}
func unconfirmed() error {
	return failure.New(3, "READ_ONLY_UNCONFIRMED", "Could not verify read-only execution conditions.")
}
func command(ctx context.Context, c *pgconn.PgConn, sql string, args [][]byte) error {
	_, err := c.ExecParams(ctx, sql, args, nil, nil, nil).Close()
	return err
}
func one(ctx context.Context, c *pgconn.PgConn, sql string, args [][]byte) ([]string, error) {
	r := c.ExecParams(ctx, sql, args, nil, nil, nil)
	var row []string
	if r.NextRow() {
		for _, v := range r.Values() {
			if v == nil {
				row = append(row, "")
			} else {
				row = append(row, string(v))
			}
		}
	}
	if r.NextRow() {
		return nil, unconfirmed()
	}
	if _, err := r.Close(); err != nil {
		return nil, err
	}
	if row == nil {
		return nil, unconfirmed()
	}
	return row, nil
}
func initialize(ctx context.Context, c *pgconn.PgConn) error {
	if err := command(ctx, c, "BEGIN READ ONLY", nil); err != nil {
		return err
	}
	if c.TxStatus() != 'T' {
		return unconfirmed()
	}
	// Verify fixed settings and read existing timeout values in milliseconds.
	row, err := one(ctx, c, `SELECT pg_catalog.current_setting('transaction_read_only'), pg_catalog.current_setting('client_encoding'), pg_catalog.current_setting('standard_conforming_strings'), pg_catalog.current_setting('search_path'), pg_catalog.current_setting('TimeZone'), pg_catalog.current_setting('DateStyle'), pg_catalog.current_setting('IntervalStyle'), pg_catalog.current_setting('bytea_output'), pg_catalog.current_setting('extra_float_digits'), (SELECT setting FROM pg_catalog.pg_settings WHERE name='statement_timeout'), (SELECT setting FROM pg_catalog.pg_settings WHERE name='lock_timeout'), (SELECT setting FROM pg_catalog.pg_settings WHERE name='idle_in_transaction_session_timeout'), pg_catalog.current_setting('server_version_num'), pg_catalog.current_setting('server_encoding')`, nil)
	if err != nil {
		return err
	}
	want := []string{"on", "UTF8", "on", "pg_catalog", "UTC", "ISO, YMD", "iso_8601", "hex", "3"}
	if len(row) != 14 || row[13] != "UTF8" {
		return unconfirmed()
	}
	for i, v := range want {
		if row[i] != v {
			return unconfirmed()
		}
	}
	ver, e := strconv.Atoi(row[12])
	if e != nil || ver/10000 < 17 || ver/10000 > 18 {
		return failure.New(3, "UNSUPPORTED_SERVER_VERSION", "Use PostgreSQL 17 or 18.")
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return unconfirmed()
	}
	ms := time.Until(deadline).Milliseconds()
	if ms < 1 {
		return failure.New(4, "TIMEOUT", "Insufficient remaining time.")
	}
	statement, e := tighter(ms, row[9])
	if e != nil {
		return e
	}
	lock, e := tighter(min(statement, 2000), row[10])
	if e != nil {
		return e
	}
	idle, e := tighter(ms, row[11])
	if e != nil {
		return e
	}
	settings := [][]byte{[]byte(strconv.FormatInt(statement, 10)), []byte(strconv.FormatInt(lock, 10)), []byte(strconv.FormatInt(idle, 10))}
	got, err := one(ctx, c, `SELECT pg_catalog.set_config('statement_timeout',$1,true), pg_catalog.set_config('lock_timeout',$2,true), pg_catalog.set_config('idle_in_transaction_session_timeout',$3,true), pg_catalog.current_setting('transaction_read_only')`, settings)
	if err != nil {
		return err
	}
	if len(got) != 4 || got[3] != "on" || c.TxStatus() != 'T' {
		return unconfirmed()
	}
	// set_config's returned text may be formatted in time units. Re-read numeric values.
	got, err = one(ctx, c, `SELECT (SELECT setting FROM pg_catalog.pg_settings WHERE name='statement_timeout'), (SELECT setting FROM pg_catalog.pg_settings WHERE name='lock_timeout'), (SELECT setting FROM pg_catalog.pg_settings WHERE name='idle_in_transaction_session_timeout'), pg_catalog.current_setting('transaction_read_only')`, nil)
	if err != nil {
		return err
	}
	if len(got) != 4 || got[3] != "on" {
		return unconfirmed()
	}
	for i, v := range settings {
		if got[i] != string(v) {
			return unconfirmed()
		}
	}
	if time.Until(deadline) < time.Millisecond {
		return failure.New(4, "TIMEOUT", "Insufficient remaining time.")
	}
	return nil
}
func tighter(n int64, s string) (int64, error) {
	v, e := strconv.ParseInt(s, 10, 64)
	if e != nil || v < 0 {
		return 0, unconfirmed()
	}
	if v > 0 && v < n {
		return v, nil
	}
	return n, nil
}
func abort(c *pgconn.PgConn) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupBudget)
	defer cancel()
	if !c.IsClosed() {
		_ = c.CancelRequest(ctx)
		_ = c.Conn().Close()
		_ = c.Close(ctx)
		return
	}
	// pgx can already be performing async cancellation after a protocol error.
	select {
	case <-c.CleanupDone():
	case <-ctx.Done():
		_ = c.Conn().Close()
	}
}
