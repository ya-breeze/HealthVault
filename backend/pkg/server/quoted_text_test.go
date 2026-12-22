package server

import (
	"strings"
	"testing"
)

func TestDropQuotedHandlesEscapedQuotes(t *testing.T) {
	got := dropQuoted(`converting "meal \"private detail\"" to a float: invalid syntax`)
	if strings.Contains(got, "private") || !strings.HasSuffix(got, "to a float: invalid syntax") {
		t.Fatalf("text = %s", got)
	}
}
