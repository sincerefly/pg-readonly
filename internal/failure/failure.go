package failure

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"net"
	"strings"
)

type Error struct {
	Exit     int    `json:"-"`
	Code     string `json:"code"`
	Hint     string `json:"hint"`
	SQLState string `json:"sqlstate,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Position int    `json:"position,omitempty"`
	Name     string `json:"name,omitempty"`
	Node     string `json:"node,omitempty"`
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
		// Only static hints and the server's numeric position are exposed.
		// A user-defined server object can raise arbitrary SQLSTATEs and messages.
		switch pg.Code {
		case "42703":
			f.Hint = "Unknown column. Check the identifier at position."
		case "42P01":
			f.Hint = "Unknown relation. Check the schema and relation at position."
		case "42883":
			f.Hint = "Unknown function or operator signature. Check the expression at position."
		case "42601":
			f.Hint = "Database rejected SQL syntax. Check the expression at position."
		}
		if pg.Position > 0 {
			f.Position = int(pg.Position)
		}
		f.SQLState = pg.Code
		return f
	}
	return New(1, code, "Request failed.")
}

// Connection classifies errors without exposing the DSN, host, server messages or paths.
func Connection(parent, connect context.Context, err error) *Error {
	if parent.Err() != nil {
		return From(parent, err, "CONNECTION_FAILED")
	}
	if errors.Is(connect.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || pgconn.Timeout(err) {
		return New(4, "CONNECT_TIMEOUT", "Connection exceeded its time budget.")
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return New(1, "DNS_FAILED", "Database hostname resolution failed.")
	}
	var cert *tls.CertificateVerificationError
	var host x509.HostnameError
	var ca x509.UnknownAuthorityError
	if errors.As(err, &cert) || errors.As(err, &host) || errors.As(err, &ca) {
		return New(1, "TLS_VERIFY_FAILED", "Database TLS certificate verification failed.")
	}
	var record tls.RecordHeaderError
	var alert tls.AlertError
	if errors.As(err, &record) || errors.As(err, &alert) {
		return New(1, "TLS_NEGOTIATION_FAILED", "Database TLS negotiation failed.")
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && strings.HasPrefix(pg.Code, "28") {
		f := New(1, "AUTH_FAILED", "Database authentication failed.")
		f.SQLState = pg.Code
		return f
	}
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if cause.Error() == "server refused TLS connection" {
			return New(1, "TLS_NEGOTIATION_FAILED", "Database refused TLS.")
		}
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return New(1, "TCP_CONNECT_FAILED", "Could not establish a TCP connection.")
	}
	return New(1, "CONNECTION_FAILED", "Database connection or startup failed.")
}
