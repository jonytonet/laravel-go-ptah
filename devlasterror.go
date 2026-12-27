package ptah

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/console"
)

// logTail is how much of the end of a log is read.
const logTail = 1 << 20

type lastErrorCommand struct {
	file   string
	frames int
	json   bool
}

func (*lastErrorCommand) Name() string { return "ptah:last-error" }
func (*lastErrorCommand) Description() string {
	return "Show the last error of the log: message, SQL, and where it happened"
}

func (l *lastErrorCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&l.file, "file", "", "Read this `file`, instead of the newest one in storage/logs")
	flags.IntVar(&l.frames, "frames", 6, "Show this many `calls` of the application when a panic left its stack")
	flags.BoolVar(&l.json, "json", false, "Print JSON")
}

func (l *lastErrorCommand) Run(ctx context.Context, c *console.Console) error {
	root := projectRoot(ctx)
	file := newestLog(filepath.Join(root, "storage", "logs"))
	if l.file != "" {
		file = inProject(root, l.file)
	}
	if info, err := os.Stat(file); err != nil || info.IsDir() {
		c.Info("No log file found in storage/logs.")
		c.Line("  (The default channel is stderr only: LOG_CHANNEL=stderr,daily keeps errors in storage/logs, or pass --file=<the file stderr goes to>.)")
		return nil
	}
	text, err := tailOf(file)
	if err != nil {
		return err
	}
	found := lastErrorIn(text, root, max(l.frames, 0))
	if found != nil {
		found.Env = string(config.From(ctx).App.Env)
	}
	switch {
	case found == nil:
		c.Infof("No ERROR-level entry in the tail of %s.", filepath.Base(file))
	case l.json:
		printJSON(c, found)
	default:
		c.Line(found.text())
	}
	return nil
}

func newestLog(dir string) string {
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	newest, at := "", int64(0)
	for _, file := range files {
		if info, err := os.Stat(file); err == nil && info.ModTime().UnixNano() > at {
			newest, at = file, info.ModTime().UnixNano()
		}
	}
	return newest
}

var ansiCode = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

func tailOf(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if info, err := file.Stat(); err == nil && info.Size() > logTail {
		if _, err := file.Seek(-logTail, io.SeekEnd); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(file)
	return ansiCode.ReplaceAllString(strings.ToValidUTF8(string(data), "�"), ""), err
}

type errorFrame struct {
	N    int    `json:"n"`
	File string `json:"file"`
	Line int    `json:"line"`
	Call string `json:"call"`
}

type loggedError struct {
	Timestamp    string       `json:"timestamp"`
	Env          string       `json:"env"`
	Level        string       `json:"level"`
	Exception    *string      `json:"exception"`
	Code         *string      `json:"code"`
	Message      string       `json:"message"`
	SQL          *string      `json:"sql"`
	File         *string      `json:"file"`
	Line         *int         `json:"line"`
	Frames       []errorFrame `json:"frames"`
	HiddenFrames int          `json:"hidden_frames"`
	ErrorID      *string      `json:"error_id"`
}

// lastErrorIn reads a log of either format, from its end.
func lastErrorIn(text, root string, frames int) *loggedError {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		fields := logFields(line)
		if strings.HasPrefix(line, "{") {
			fields = map[string]string{}
			entry, _ := decodeJSON([]byte(line))
			for key, value := range asMap(entry) {
				fields[key] = scalarText(value)
			}
		}
		if strings.EqualFold(fields["level"], "error") {
			return errorFrom(fields, root, frames)
		}
	}
	return nil
}

// logFields reads key=value key="quoted value".
func logFields(line string) map[string]string {
	out := map[string]string{}
	for line != "" {
		key, rest, ok := strings.Cut(line, "=")
		if !ok || strings.ContainsAny(key, " \"") {
			break
		}
		value := rest
		if quoted, err := strconv.QuotedPrefix(rest); err == nil {
			value, _ = strconv.Unquote(quoted)
			rest = rest[len(quoted):]
		} else {
			value, rest, _ = strings.Cut(rest, " ")
		}
		if _, known := out[key]; !known {
			out[key] = value
		}
		line = strings.TrimLeft(rest, " ")
	}
	return out
}

func errorFrom(fields map[string]string, root string, frames int) *loggedError {
	filled := func(text string) *string {
		if text == "" {
			return nil
		}
		return &text
	}
	message := firstFilled(fields["message"], fields["msg"])
	if cause := fields["error"]; cause != "" {
		message += ": " + cause
	}
	message, sql := splitSQL(message)
	out := &loggedError{
		Timestamp: fields["time"], Level: "ERROR", Exception: filled(fields["type"]), Message: message, SQL: filled(sql),
		Frames: []errorFrame{}, ErrorID: filled(fields["request_id"]),
	}
	if file, line, ok := position(fields["location"]); ok {
		file = relativeTo(root, file)
		out.File, out.Line = &file, &line
	}
	stack := strings.Split(fields["stack"], "\n")
	n := 0
	for i := 1; i < len(stack); i++ {
		file, line, ok := position(strings.TrimSpace(stack[i]))
		if !ok || !strings.HasPrefix(stack[i], "\t") {
			continue
		}
		n++
		rel := relativeTo(root, file)
		if rel == filepath.ToSlash(file) || len(out.Frames) == frames {
			out.HiddenFrames++
			continue
		}
		call, _, _ := strings.Cut(strings.TrimPrefix(stack[i-1], "created by "), "(0x")
		out.Frames = append(out.Frames, errorFrame{N: n, File: rel, Line: line, Call: strings.TrimSuffix(call, "(...)")})
	}
	return out
}

// position splits file.go:12, with or without the +0x1f of a stack.
func position(text string) (file string, line int, ok bool) {
	text, _, _ = strings.Cut(text, " +0x")
	i := strings.LastIndexByte(text, ':')
	if i <= 0 {
		return "", 0, false
	}
	line, err := strconv.Atoi(text[i+1:])
	return text[:i], line, err == nil
}

// splitSQL separates the query the framework adds to a database error.
func splitSQL(message string) (text, sql string) {
	before, after, ok := strings.Cut(message, " (SQL: ")
	if !ok {
		return strings.TrimSpace(message), ""
	}
	return strings.TrimSpace(before), oneLine(strings.TrimSuffix(strings.TrimSpace(after), ")"), 2000)
}

func (e *loggedError) text() string {
	head := "[" + e.Timestamp + "] " + e.Level
	if e.Exception != nil {
		head += "  " + *e.Exception
	}
	lines := []string{head, e.Message}
	if e.SQL != nil {
		lines = append(lines, "SQL: "+*e.SQL)
	}
	if e.File != nil {
		lines = append(lines, fmt.Sprintf("at %s:%d", *e.File, *e.Line))
	}
	if len(e.Frames) > 0 {
		lines = append(lines, fmt.Sprintf("app frames (%d shown, %d hidden):", len(e.Frames), e.HiddenFrames))
		for _, f := range e.Frames {
			lines = append(lines, fmt.Sprintf("  #%d %s:%d  %s", f.N, f.File, f.Line, f.Call))
		}
	}
	if e.ErrorID != nil {
		lines = append(lines, "request: "+*e.ErrorID)
	}
	return strings.Join(lines, "\n")
}
