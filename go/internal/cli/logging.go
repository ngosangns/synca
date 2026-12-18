package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/ngosangns/synca/go/internal/logx"
)

// configureLogging strips the global logging flags (--verbose, --debug,
// --log-level, --log-file) from args, then installs the logger from flags and
// the SYNCA_LOG, SYNCA_DEBUG and SYNCA_LOG_FILE variables. The flags may
// appear anywhere before a bare "--".
func configureLogging(args []string, getenv func(string) string, stderr io.Writer) ([]string, error) {
	var opts logx.Options
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		name, val, hasVal := strings.Cut(a, "=")
		switch name {
		case "--verbose":
			opts.Verbose = !hasVal || val == "true"
		case "--debug":
			opts.Debug = !hasVal || val == "true"
		case "--log-level", "--log-file":
			if !hasVal {
				if i+1 >= len(args) {
					return rest, fmt.Errorf("%s needs a value", name)
				}
				i++
				val = args[i]
			}
			if name == "--log-level" {
				opts.Level = val
			} else {
				opts.File = val
			}
		default:
			rest = append(rest, a)
		}
	}
	level, file, err := logx.Resolve(opts, getenv)
	if err != nil {
		return rest, err
	}
	logx.Setup(level, stderr, file)
	return rest, nil
}
