package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		sql  string
		exit int
		code string
	}{
		{nil, "", 2, "INVALID_USAGE"}, {[]string{"query"}, "select 1; select 2", 3, "MULTIPLE_STATEMENTS"}, {[]string{"query"}, "select 1", 2, "INVALID_CONFIG"}, {[]string{"query"}, strings.Repeat("a", 65537), 4, "INPUT_TOO_LARGE"},
	} {
		var out, err bytes.Buffer
		got := Run(context.Background(), tc.args, strings.NewReader(tc.sql), &out, &err, "secret")
		if got != tc.exit || out.Len() != 0 || !strings.Contains(err.String(), tc.code) || strings.Contains(err.String(), "secret") {
			t.Errorf("exit=%d stdout=%q stderr=%q", got, out.String(), err.String())
		}
	}
}
func TestBlockedInput(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	var out, err bytes.Buffer
	if got := Run(context.Background(), []string{"query", "--timeout", "10ms"}, r, &out, &err, ""); got != 4 || out.Len() != 0 {
		t.Fatalf("exit=%d", got)
	}
}

func TestHelpCapabilities(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"query", "--help"}, {"capabilities"}} {
		var out, err bytes.Buffer
		if code := Run(context.Background(), args, strings.NewReader(""), &out, &err, ""); code != 0 || out.Len() == 0 || err.Len() != 0 {
			t.Fatalf("%v code=%d stderr=%s", args, code, err.String())
		}
	}
}
