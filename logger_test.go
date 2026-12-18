package orm

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestConsoleStyle pins the GoForj palette separately from timing and terminal detection.
func TestConsoleStyle(t *testing.T) {
	var out bytes.Buffer
	l := NewConsoleLogger(&out)
	if l.Color {
		t.Fatal("redirected output has color")
	}
	s := statement{logger: l, text: "SELECT ?", rows: 2}
	s.printLine(slog.LevelInfo, 1250*time.Microsecond, "")
	if got := out.String(); got != "SELECT ? · duration 1.25ms · rows 2\n" {
		t.Fatal(got)
	}
	l.Color = true
	for _, tc := range []struct {
		level         slog.Level
		prefix, color string
	}{
		{slog.LevelInfo, "", "\033[92m"},
		{slog.LevelWarn, "\033[33mSLOW \033[0m", "\033[33m"},
		{slog.LevelError, "\033[31mERROR \033[0m", "\033[31m"},
	} {
		out.Reset()
		s.printLine(tc.level, 2*time.Millisecond, "db.go:42")
		want := tc.prefix + "\033[95mSELECT\033[97m \033[94m?\033[0m\033[90m · duration \033[0m" + tc.color + "2ms\033[0m\033[90m · rows \033[0m\033[92m2\033[0m\033[90m #db.go:42\033[0m\n"
		if got := out.String(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	for _, key := range []string{"NO_COLOR", "TERM"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "dumb")
			if NewConsoleLogger(os.Stderr).Color {
				t.Fatal("expected plain stderr")
			}
		})
	}
}

// TestConsoleConcurrency exercises session copies sharing a nonconcurrent destination.
func TestConsoleConcurrency(t *testing.T) {
	var out bytes.Buffer
	logger := NewConsoleLogger(&out)
	logger.ShowArgs = true
	d := DB{cfg: &Config{Logger: logger}}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() { d.traceSQL(t.Context(), "SELECT ?\r\n", []any{"edge\n\033[31m"}).single(nil) })
	}
	wg.Wait()
	if strings.Count(out.String(), "\n") != 32 || strings.ContainsAny(out.String(), "\r\033") || strings.Count(out.String(), " · args [edge") != 32 {
		t.Fatal(out.String())
	}
}

// TestStatementDefaults keeps disabled traces cheap and structured errors free of driver text.
func TestStatementDefaults(t *testing.T) {
	d := DB{cfg: &Config{}}
	if s := d.traceSQL(t.Context(), "SELECT ?", nil); s != nil {
		t.Fatal(s)
	}
	if s := d.Debug().traceSQL(t.Context(), "SELECT ?", []any{"private"}); s.logger.console == nil || len(s.args) != 0 {
		t.Fatal(s)
	}
	var out bytes.Buffer
	d.cfg.Logger = NewLogger(slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelWarn})))
	d.traceSQL(t.Context(), "SELECT ?", nil).single(nil)
	if out.Len() != 0 {
		t.Fatal(out.String())
	}
	d.traceSQL(t.Context(), "SELECT ?", []any{"private"}).single(errors.New("private"))
	if !strings.Contains(out.String(), "\"level\":\"ERROR\"") || strings.Contains(out.String(), "private") {
		t.Fatal(out.String())
	}
}

// TestConsoleSQL keeps highlighting separate from SQL execution and plain output.
func TestConsoleSQL(t *testing.T) {
	for _, tc := range []struct{ text, styled string }{
		{"select COUNT(*)", "\033[95mselect\033[97m \033[96mCOUNT\033[97m(*)"},
		{"\"from\" `order` café2", "\033[97m\"from\" `order` café2"},
		{"'it''s ? SELECT'", "\033[92m'it''s ? SELECT'"},
		{"$12, ?3", "\033[94m$12\033[97m, \033[94m?3"},
		{"NULL, 24", "\033[92mNULL\033[97m, \033[92m24"},
		{"-- ?\nFROM", "\033[90m-- ?\033[97m \033[95mFROM"},
		{"/* SELECT */$1", "\033[90m/* SELECT */\033[94m$1"},
		{"/* unfinished", "\033[90m/* unfinished"},
		{"-- end", "\033[90m-- end"},
		{"'\033[31m", "\033[92m' [31m"},
		{"$x", "\033[97m$x"},
	} {
		var line strings.Builder
		writeConsoleSQL(&line, tc.text)
		if got := line.String(); got != tc.styled+"\033[0m" {
			t.Errorf("%q gave %q", tc.text, got)
		}
	}
}

// TestLoggedArguments keeps earlier records stable when a batch reuses its argument slice.
func TestLoggedArguments(t *testing.T) {
	var captured []any
	handler := slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == "args" {
			captured = a.Value.Any().([]any)
		}
		return a
	}})
	l := NewLogger(slog.New(handler))
	l.ShowArgs = true
	d := DB{cfg: &Config{Logger: l}}
	args := []any{"first"}
	d.traceSQL(t.Context(), "SELECT ?", args).single(nil)
	args[0] = "second"
	if len(captured) != 1 || captured[0] != "first" {
		t.Fatal(captured)
	}
}
