package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Logger records SQL statements. Configure it before Open.
// SQL literals are visible even when ShowArgs is false. Use placeholders for private data.
type Logger struct {
	// SlowThreshold promotes successful statements to warnings. Zero disables warnings.
	SlowThreshold time.Duration
	// SlowOnly suppresses ordinary successes unless Debug is active.
	SlowOnly bool
	// ShowArgs includes bound values separately from SQL. Values may be sensitive.
	ShowArgs bool
	// ShowCaller includes the first file and line outside the ORM.
	ShowCaller bool
	// Color controls console styling. NewConsoleLogger detects terminal output.
	Color bool

	console *log.Logger
	log     *slog.Logger
}

// NewLogger sends statement text and typed fields to a caller-owned slog logger.
func NewLogger(log *slog.Logger) *Logger { return &Logger{log: log} }

// NewConsoleLogger writes one line per statement, respecting NO_COLOR and TERM=dumb.
func NewConsoleLogger(out io.Writer) *Logger {
	l := &Logger{console: log.New(out, "", 0)}
	if f, ok := out.(*os.File); ok && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" {
		info, err := f.Stat()
		l.Color = err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	return l
}

// Debug logs statements for this session copy, defaulting to the console on stderr.
func (d DB) Debug() DB { d.debug = true; return d }

// Debug logs this query and its eager loads without changing the base query.
func (q Query[T]) Debug() Query[T] { q.db = q.db.Debug(); return q }

// Debug preserves generated filters and relationship methods on the traced query.
func (b Bound[T, K, Q]) Debug() Q { return b.next(b.Query.Debug()) }

// Debug keeps append-only queries read-only apart from inserts.
func (a AppendQuery[T]) Debug() AppendQuery[T] { a.q = a.q.Debug(); return a }

// Debug retains filtered cleanup on keyless queries.
func (k KeylessQuery[T]) Debug() KeylessQuery[T] { k.q = k.q.Debug(); return k }

// sameSession ignores diagnostics when checking whether two queries may share a connection.
func (d DB) sameSession(other DB) bool {
	d.debug = other.debug
	return d == other
}

// statement holds timing state only while a logged statement owns its cursor.
type statement struct {
	logger *Logger
	ctx    context.Context
	start  time.Time
	text   string
	args   []any
	rows   int64
	debug  bool
}

// traceSQL keeps clock reads and caller lookups off the default execution path.
func (d DB) traceSQL(ctx context.Context, text string, args []any) *statement {
	l := d.cfg.Logger
	if l == nil {
		if !d.debug {
			return nil
		}
		l = NewConsoleLogger(os.Stderr)
	}
	s := &statement{logger: l, ctx: ctx, text: text, debug: d.debug, start: time.Now()}
	if l.ShowArgs {
		s.args = args
	}
	return s
}

// finish records the outcome without forwarding potentially sensitive driver messages.
func (s *statement) finish(err error) {
	if s == nil {
		return
	}
	elapsed := time.Since(s.start)
	l := s.logger
	level := slog.LevelInfo
	switch {
	case err != nil:
		level = slog.LevelError
	case l.SlowThreshold > 0 && elapsed >= l.SlowThreshold:
		level = slog.LevelWarn
	case l.SlowOnly && !s.debug:
		return
	}
	if l.log != nil && !l.log.Enabled(s.ctx, level) {
		return
	}
	var caller string
	if l.ShowCaller {
		caller = sqlCaller()
	}
	if l.console != nil {
		s.printLine(level, elapsed, caller)
		return
	}
	attrs := []slog.Attr{slog.String("sql", s.text), slog.Duration("duration", elapsed)}
	if s.rows >= 0 {
		attrs = append(attrs, slog.Int64("rows", s.rows))
	}
	if len(s.args) > 0 {
		// Batch writes reuse the argument slice after the handler returns.
		attrs = append(attrs, slog.Any("args", slices.Clone(s.args)))
	}
	if caller != "" {
		attrs = append(attrs, slog.String("caller", caller))
	}
	if err != nil {
		attrs = append(attrs, slog.String("error_type", fmt.Sprintf("%T", err)))
	}
	log := l.log
	if log == nil {
		log = slog.Default()
	}
	log.LogAttrs(s.ctx, level, "database statement", attrs...)
}

// sqlCaller skips internal frames even when a generated query uses several adapters.
func sqlCaller() string {
	var pcs [48]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		f, more := frames.Next()
		if !strings.HasPrefix(f.Function, "goforj.dev/orm.") && !strings.HasPrefix(f.Function, "runtime.") && !strings.HasPrefix(f.Function, "slices.") {
			return filepath.Base(f.File) + ":" + strconv.Itoa(f.Line)
		}
		if !more {
			return ""
		}
	}
}

// singleLine prevents SQL and argument text from supplying terminal control sequences.
func singleLine(text string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r >= 127 && r <= 159 {
			return ' '
		}
		return r
	}, text)
}

// printLine uses the same message, separator and value colors as the GoForj console.
func (s *statement) printLine(level slog.Level, elapsed time.Duration, caller string) {
	var muted, green, yellow, red, reset string
	if s.logger.Color {
		muted, green, yellow, red, reset = "\033[90m", "\033[92m", "\033[33m", "\033[31m", "\033[0m"
	}
	var line strings.Builder
	color := green
	switch level {
	case slog.LevelWarn:
		color = yellow
		line.WriteString(yellow + "SLOW " + reset)
	case slog.LevelError:
		color = red
		line.WriteString(red + "ERROR " + reset)
	}
	if s.logger.Color {
		writeConsoleSQL(&line, s.text)
	} else {
		line.WriteString(singleLine(s.text))
	}
	line.WriteString(muted + " · duration " + reset + color + elapsed.Round(time.Microsecond).String() + reset)
	if s.rows >= 0 {
		line.WriteString(muted + " · rows " + reset + green + strconv.FormatInt(s.rows, 10) + reset)
	}
	if len(s.args) > 0 {
		line.WriteString(muted + " · args " + reset + green + singleLine(fmt.Sprint(s.args)) + reset)
	}
	if caller != "" {
		line.WriteString(muted + " #" + singleLine(caller) + reset)
	}
	s.logger.console.Print(line.String())
}

// prepareBatch logs failed prepares here because no execution will follow.
// Successful statements are timed separately for each set of arguments.
func (d DB) prepareBatch(ctx context.Context, text string) (*sql.Stmt, error) {
	trace := d.traceSQL(ctx, text, nil)
	stmt, err := d.tx.PrepareContext(ctx, text)
	if err != nil {
		trace.finish(err)
	}
	return stmt, err
}

// execSQL covers direct, cached and batch-prepared writes without changing their executor.
func (d DB) execSQL(ctx context.Context, exec func(context.Context, string, ...any) (sql.Result, error), text string, args ...any) (sql.Result, error) {
	s := d.traceSQL(ctx, text, args)
	result, err := exec(ctx, text, args...)
	if s != nil {
		s.rows = -1
		if err == nil {
			if n, e := result.RowsAffected(); e == nil {
				s.rows = n
			}
		}
		s.finish(err)
	}
	return result, err
}

// single records an empty lookup as a successful statement with zero rows.
func (s *statement) single(err error) {
	if s == nil {
		return
	}
	if err == nil {
		s.rows = 1
	} else if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	s.finish(err)
}

// statementRows counts rows as consumed, including streamed reads and RETURNING.
type statementRows struct {
	*sql.Rows
	trace *statement
}

// modelRows tracks preparation inside the same trace as the read it serves.
func (d DB) modelRows(ctx context.Context, text string, args ...any) (statementRows, error) {
	trace := d.traceSQL(ctx, text, args)
	if entry := d.automaticRead(ctx, text, args); entry != nil {
		defer mysqlReads.release(entry)
		rows, err := entry.stmt.QueryContext(ctx, args...)
		return tracedRows(trace, rows, err)
	}
	rows, err := d.conn().QueryContext(ctx, text, args...)
	return tracedRows(trace, rows, err)
}

// querySQL defers timing until the cursor is exhausted or explicitly closed.
func (d DB) querySQL(ctx context.Context, c executor, text string, args ...any) (statementRows, error) {
	s := d.traceSQL(ctx, text, args)
	rows, err := c.QueryContext(ctx, text, args...)
	return tracedRows(s, rows, err)
}

// tracedRows leaves successful reads open until the caller consumes the cursor.
func tracedRows(s *statement, rows *sql.Rows, err error) (statementRows, error) {
	if err != nil {
		s.finish(err)
		return statementRows{}, err
	}
	return statementRows{rows, s}, nil
}

// finish releases the trace once, even if the caller also defers Close.
func (r *statementRows) finish(err error) {
	s := r.trace
	r.trace = nil
	s.finish(err)
}

// Next stops the clock before relationship loaders start their own queries.
func (r *statementRows) Next() bool {
	ok := r.Rows.Next()
	if r.trace != nil {
		if ok {
			r.trace.rows++
		} else {
			r.finish(r.Err())
		}
	}
	return ok
}

// Scan includes conversion failures that sql.Rows.Err does not report.
func (r *statementRows) Scan(dest ...any) error {
	err := r.Rows.Scan(dest...)
	if err != nil {
		r.finish(err)
	}
	return err
}

// Close handles early exits from streaming queries.
func (r *statementRows) Close() error {
	err := r.Rows.Close()
	if r.trace != nil {
		if err != nil {
			r.finish(err)
		} else {
			r.finish(r.Err())
		}
	}
	return err
}
