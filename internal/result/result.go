package result

import (
	"bytes"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sincerefly/pg-readonly/internal/failure"
)

const MaxRows = 1000
const MaxColumns = 128
const MaxBytes = 8 * 1024 * 1024

type Column struct {
	Name    string `json:"name"`
	TypeOID uint32 `json:"type_oid"`
}
type Buffer struct {
	b                   bytes.Buffer
	rows, maxRows, cols int
	maxBytes            int
	truncate            bool
	truncated           bool
}

func limit(code string, n int) *failure.Error {
	e := failure.New(4, code, "Narrow the query to fit the result limits.")
	e.Limit = n
	return e
}
func New(fields []pgconn.FieldDescription, maxRows, maxBytes int) (*Buffer, error) {
	return NewOptions(fields, maxRows, maxBytes, false)
}
func NewOptions(fields []pgconn.FieldDescription, maxRows, maxBytes int, truncate bool) (*Buffer, error) {
	if len(fields) > MaxColumns {
		return nil, limit("COLUMN_LIMIT_EXCEEDED", MaxColumns)
	}
	b := &Buffer{maxRows: maxRows, maxBytes: maxBytes, cols: len(fields), truncate: truncate}
	cols := make([]Column, len(fields))
	for i, f := range fields {
		if f.Format != 0 {
			return nil, failure.New(1, "QUERY_FAILED", "Expected text results.")
		}
		cols[i] = Column{f.Name, f.DataTypeOID}
	}
	data, err := marshal(cols)
	if err != nil {
		return nil, err
	}
	if err = b.add([]byte(`{"columns":`)); err != nil {
		return nil, err
	}
	if err = b.add(data); err != nil {
		return nil, err
	}
	if err = b.add([]byte(`,"rows":[`)); err != nil {
		return nil, err
	}
	return b, nil
}
func (b *Buffer) add(p []byte) error {
	// Reserve final ]} and newline throughout encoding.
	reserve := 3
	if b.truncate {
		reserve += len(`,"truncated":true`)
	}
	if len(p) > b.maxBytes-reserve-b.b.Len() {
		return limit("RESULT_TOO_LARGE", b.maxBytes)
	}
	_, err := b.b.Write(p)
	return err
}
func (b *Buffer) Row(vals [][]byte) error {
	if b.rows >= b.maxRows {
		if b.truncate {
			b.truncated = true
			return nil
		}
		return limit("ROW_LIMIT_EXCEEDED", b.maxRows)
	}
	if len(vals) != b.cols {
		return failure.New(1, "QUERY_FAILED", "Unexpected result shape.")
	}
	if b.rows > 0 {
		if err := b.add([]byte(",")); err != nil {
			return err
		}
	}
	if err := b.add([]byte("[")); err != nil {
		return err
	}
	for i, v := range vals {
		if i > 0 {
			if err := b.add([]byte(",")); err != nil {
				return err
			}
		}
		if v == nil {
			if err := b.add([]byte("null")); err != nil {
				return err
			}
			continue
		}
		if len(v) > b.maxBytes-3-b.b.Len() {
			return limit("RESULT_TOO_LARGE", b.maxBytes)
		}
		p, err := marshal(string(v))
		if err != nil {
			return err
		}
		if err = b.add(p); err != nil {
			return err
		}
	}
	if err := b.add([]byte("]")); err != nil {
		return err
	}
	b.rows++
	return nil
}

// Truncated reports that a complete extra row was observed.
func (b *Buffer) Truncated() bool { return b.truncated }

func (b *Buffer) Finish() []byte {
	b.b.WriteByte(']')
	if b.truncated {
		b.b.WriteString(`,"truncated":true`)
	}
	b.b.WriteString("}\n")
	return b.b.Bytes()
}
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
