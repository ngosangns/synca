// Package logx is synca's diagnostic log. It writes to stderr and, when asked,
// to a file. It never writes to stdout, so command output and --json stay
// machine-readable. The default level is warn, so nothing new appears unless
// something is wrong or the user turns logging up.
package logx

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// LevelTrace is below debug. It adds request and subprocess detail.
const LevelTrace = slog.Level(-8)

// MaxFileSize is the size at which the log file is rotated to <path>.1 when opened.
const MaxFileSize = 5 << 20

// Environment variables.
const (
	EnvLevel = "SYNCA_LOG"      // off|error|warn|info|debug|trace
	EnvDebug = "SYNCA_DEBUG"    // 1/true: same as SYNCA_LOG=debug
	EnvFile  = "SYNCA_LOG_FILE" // also append logs to this file
)

// Off disables all output.
const levelOff = slog.Level(100)

var (
	mu      sync.RWMutex
	current = slog.New(slog.NewTextHandler(io.Discard, nil))
	level   = new(slog.LevelVar)
	closer  io.Closer
)

func init() {
	level.Set(slog.LevelWarn)
	current = build(os.Stderr, nil)
}

// L returns the process logger.
func L() *slog.Logger {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

// Debug, Info, Warn and Error log through the process logger.
func Debug(msg string, args ...any) { L().Debug(msg, args...) }
func Info(msg string, args ...any)  { L().Info(msg, args...) }
func Warn(msg string, args ...any)  { L().Warn(msg, args...) }
func Error(msg string, args ...any) { L().Error(msg, args...) }
func Trace(msg string, args ...any) { L().Log(context.Background(), LevelTrace, msg, args...) }

// Enabled reports whether level l would be written.
func Enabled(l slog.Level) bool { return level.Level() <= l }

// ParseLevel accepts off, error, warn, info, debug and trace.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "none", "quiet":
		return levelOff, nil
	case "error":
		return slog.LevelError, nil
	case "warn", "warning", "":
		return slog.LevelWarn, nil
	case "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "trace":
		return LevelTrace, nil
	}
	return slog.LevelWarn, fmt.Errorf("invalid log level %q (use off|error|warn|info|debug|trace)", s)
}

// Options are the settings a caller resolved from flags. Empty fields fall
// back to the environment, then to the default.
type Options struct {
	Level   string // --log-level
	Debug   bool   // --debug
	Verbose bool   // --verbose (info)
	File    string // --log-file
}

// Resolve picks the level and file. Precedence: --log-level, --debug,
// --verbose, SYNCA_LOG, SYNCA_DEBUG, default warn.
func Resolve(o Options, getenv func(string) string) (slog.Level, string, error) {
	file := o.File
	if file == "" {
		file = getenv(EnvFile)
	}
	switch {
	case o.Level != "":
		l, err := ParseLevel(o.Level)
		return l, file, err
	case o.Debug:
		return slog.LevelDebug, file, nil
	case o.Verbose:
		return slog.LevelInfo, file, nil
	}
	if v := getenv(EnvLevel); v != "" {
		l, err := ParseLevel(v)
		if err != nil {
			return slog.LevelWarn, file, fmt.Errorf("%s: %w", EnvLevel, err)
		}
		return l, file, nil
	}
	switch strings.ToLower(getenv(EnvDebug)) {
	case "1", "true", "yes", "on":
		return slog.LevelDebug, file, nil
	}
	return slog.LevelWarn, file, nil
}

// Setup installs the process logger. stderr receives the log; file, when not
// empty, receives a copy (rotated to file.1 once it passes MaxFileSize).
func Setup(l slog.Level, stderr io.Writer, file string) {
	level.Set(l)
	var extra io.Writer
	var c io.Closer
	var ferr error
	if file != "" && l < levelOff {
		f, err := openLogFile(file)
		if err != nil {
			ferr = err
		} else {
			extra, c = f, f
		}
	}
	mu.Lock()
	if closer != nil {
		_ = closer.Close()
	}
	closer = c
	current = build(stderr, extra)
	mu.Unlock()
	if ferr != nil {
		Warn("log file unavailable", "path", file, "err", ferr)
	}
}

// Close flushes and closes the log file.
func Close() {
	mu.Lock()
	defer mu.Unlock()
	if closer != nil {
		_ = closer.Close()
		closer = nil
	}
}

func openLogFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if st, err := os.Stat(path); err == nil && st.Size() > MaxFileSize {
		_ = os.Rename(path, path+".1")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

func build(stderr io.Writer, file io.Writer) *slog.Logger {
	w := stderr
	if file != nil {
		w = io.MultiWriter(stderr, file)
	}
	h := slog.NewTextHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.LevelKey {
				if lv, ok := a.Value.Any().(slog.Level); ok && lv == LevelTrace {
					a.Value = slog.StringValue("TRACE")
				}
			}
			return redactAttr(a)
		},
	})
	return slog.New(h).With("pid", os.Getpid())
}

var sensitiveKey = regexp.MustCompile(`(?i)(token|secret|password|passwd|api[-_]?key|authorization|cookie|credential|prompt|bearer|private[-_]?key)`)

var valuePatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)(authorization:\s*)(bearer|basic|token)?\s*[^\s,;"']+`), "${1}${2} " + Mask},
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`), "${1} " + Mask},
	{regexp.MustCompile(`(?i)(://[^/\s:@?#]*:)[^/\s?#"']+@`), "${1}" + Mask + "@"},
	{regexp.MustCompile(`(?i)(--?[a-z-]*(?:token|secret|password|api-?key|key)[a-z-]*[= ])[^\s"']+`), "${1}" + Mask},
	{regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:TOKEN|SECRET|PASSWORD|API_?KEY|KEY)[A-Z0-9_]*=)[^\s"']+`), "${1}" + Mask},
	{regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:TOKEN|SECRET|PASSWORD|API_?KEY|KEY)[A-Z0-9_]*=|--?[a-z-]*(?:token|secret|password|api-?key|key)[a-z-]*[= ])("[^"]*"|'[^']*')`), "${1}" + Mask},
	{regexp.MustCompile(`(?i)\b([a-z0-9_-]*(?:token|secret|password|api[-_]?key)[a-z0-9_-]*:[ \t]+)[^\s"']+`), "${1}" + Mask},
	{regexp.MustCompile(`(?i)([?&](?:access_token|token|api_?key|key|secret|password|sig|signature)=)[^&\s"']+`), "${1}" + Mask},
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{16,}|xox[abprs]-[A-Za-z0-9-]{10,})\b`), Mask},
}

// Mask replaces a secret in logs.
const Mask = "[REDACTED]"

// Redact masks secret-looking text: Authorization and Bearer values, URL
// passwords, token flags and KEY=value pairs, query secrets and well-known
// token shapes.
func Redact(s string) string {
	for _, p := range valuePatterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

func redactAttr(a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey || a.Key == slog.LevelKey {
		return a
	}
	if a.Key != slog.MessageKey && sensitiveKey.MatchString(a.Key) {
		a.Value = slog.StringValue(Mask)
		return a
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(Redact(v.String()))
	case slog.KindAny:
		switch x := v.Any().(type) {
		case error:
			a.Value = slog.StringValue(Redact(x.Error()))
		case fmt.Stringer:
			a.Value = slog.StringValue(Redact(x.String()))
		}
	}
	return a
}

// Transport logs each request's method, host, path (never the query), status
// and duration at debug. Headers and bodies are never logged.
func Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &loggingTransport{base: base}
}

type loggingTransport struct{ base http.RoundTripper }

func (t *loggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.base.RoundTrip(req)
	host, path := req.URL.Host, req.URL.Path
	if err != nil {
		Debug("http request failed", "method", req.Method, "host", host, "path", path, "elapsed", time.Since(start).Round(time.Millisecond), "err", err)
		return resp, err
	}
	lvl := slog.LevelDebug
	if resp.StatusCode >= 500 {
		lvl = slog.LevelDebug
	}
	L().Log(req.Context(), lvl, "http request", "method", req.Method, "host", host, "path", path, "status", resp.StatusCode, "elapsed", time.Since(start).Round(time.Millisecond))
	return resp, nil
}
