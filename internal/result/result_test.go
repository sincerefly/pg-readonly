package result

import (
	"encoding/json"
	"github.com/jackc/pgx/v5/pgconn"
	"strings"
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

func TestHTMLAndTruncate(t *testing.T) {
	b, e := NewOptions([]pgconn.FieldDescription{{Name: "x", DataTypeOID: 25}}, 1, 1000, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = b.Row([][]byte{[]byte("<a>&")}); e != nil {
		t.Fatal(e)
	}
	if b.Truncated() {
		t.Fatal("exact row limit is not proof of truncation")
	}
	if e = b.Row([][]byte{[]byte("discard")}); e != nil {
		t.Fatal(e)
	}
	if !b.Truncated() {
		t.Fatal("additional row must mark truncation")
	}
	out := string(b.Finish())
	if !strings.Contains(out, "<a>&") || !strings.Contains(out, `"truncated":true`) || strings.Contains(out, "discard") {
		t.Fatal(out)
	}
}
