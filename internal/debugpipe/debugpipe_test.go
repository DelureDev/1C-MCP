package debugpipe

import "testing"

func TestPipeName(t *testing.T) {
	valid := "01234567-89ab-cdef-0123-456789abcdef"
	for _, id := range []string{"", valid[:35], valid + "a", "01234567-89AB-cdef-0123-456789abcdef", "01234567/89ab-cdef-0123-456789abcdef", "01234567-89ab-cdef-0123-456789abcdeg", `\\server\pipe\name`, valid[:35] + "\x00"} {
		if _, err := pipeName(id); err == nil {
			t.Errorf("accepted %q", id)
		}
	}
	if got, err := pipeName(valid); err != nil || got != `\\.\pipe\onec-mcp-debug-`+valid {
		t.Fatalf("name = %q, %v", got, err)
	}
}
