package result

import (
	"encoding/json"
	"github.com/jackc/pgx/v5/pgconn"
	"testing"
)

func TestLimits(t *testing.T) {
	fields := []pgconn.FieldDescription{{Name: "x", DataTypeOID: 20}, {Name: "x", DataTypeOID: 25}}
	b, e := New(fields, 1, 1000)
	if e != nil {
		t.Fatal(e)
	}
	if e = b.Row([][]byte{[]byte("9223372036854775807"), nil}); e != nil {
		t.Fatal(e)
	}
	if e = b.Row([][]byte{[]byte("1"), []byte("null")}); e == nil {
		t.Fatal("row limit not enforced")
	}
	out := b.Finish()
	if !json.Valid(out) {
		t.Fatal(string(out))
	}
	exact, e := New(fields, 1, len(out))
	if e != nil {
		t.Fatal(e)
	}
	if e = exact.Row([][]byte{[]byte("9223372036854775807"), nil}); e != nil {
		t.Fatal(e)
	}
	if len(exact.Finish()) != len(out) {
		t.Fatal("length mismatch")
	}
	smaller, e := New(fields, 1, len(out)-1)
	if e != nil {
		t.Fatal(e)
	}
	if e = smaller.Row([][]byte{[]byte("9223372036854775807"), nil}); e == nil {
		t.Fatal("byte limit not enforced")
	}
}
