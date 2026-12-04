package redact

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	in := "mail jane.doe@example.com ssn 123-45-6789 key sk-abcdefghijklmnop1234"
	out := Redact(in)
	for _, leak := range []string{"jane.doe@example.com", "123-45-6789", "sk-abcdefghijklmnop1234"} {
		if strings.Contains(out, leak) {
			t.Fatalf("leaked %q in %q", leak, out)
		}
	}
	if HasPII("just a normal sentence") || !HasPII("contact bob@corp.io") {
		t.Fatal("HasPII wrong")
	}
}
