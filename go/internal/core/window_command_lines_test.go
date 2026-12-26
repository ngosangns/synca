package core

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// The window writes `--command` for an imported server. These are the lines its
// test (apps/synca-gpui, shell_quote) produces for each argument list.
func TestCommandLinesTheWindowWrites(t *testing.T) {
	data, err := os.ReadFile("testdata/window_command_lines.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Argv []string
		Line string
	}
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatal(err, len(cases))
	}
	for _, c := range cases {
		if got := ParseCommandLine(c.Line); !reflect.DeepEqual(got, c.Argv) {
			t.Errorf("%q split as %q, want %q", c.Line, got, c.Argv)
		}
	}
}
