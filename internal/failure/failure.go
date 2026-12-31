package failure

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

type Error struct {
	Exit     int    `json:"-"`
	Code     string `json:"code"`
	Hint     string `json:"hint"`
	SQLState string `json:"sqlstate,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

func (e *Error) Error() string               { return e.Code }
func New(exit int, code, hint string) *Error { return &Error{Exit: exit, Code: code, Hint: hint} }
func From(ctx context.Context, err error, code string) *Error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return New(130, "INTERRUPTED", "Request interrupted.")
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || pgconn.Timeout(err) {
		return New(4, "TIMEOUT", "Request exceeded its time budget.")
	}
	var f *Error
	if errors.As(err, &f) {
		return f
	}
	var wire *pgproto3.ExceededMaxBodyLenErr
	if errors.As(err, &wire) {
		f := New(4, "PROTOCOL_MESSAGE_TOO_LARGE", "Database message exceeds the wire limit.")
		f.Limit = wire.MaxExpectedBodyLen
		return f
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "57014", "25P03", "25P04":
			f = New(4, "TIMEOUT", "Database canceled the request.")
		case "55P03":
			f = New(4, "LOCK_TIMEOUT", "Database lock unavailable.")
		default:
			f = New(1, code, "Database request failed.")
		}
		f.SQLState = pg.Code
		return f
	}
	return New(1, code, "Request failed.")
}
