package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/krish2005tech/burrow/internal/protocol"

	"golang.org/x/term"
)

const (
	bold   = "1"
	dim    = "2"
	red    = "31"
	green  = "32"
	yellow = "33"
	cyan   = "36"
)

// ui prints the client's output. Its methods are safe for concurrent use.
type ui struct {
	mu    sync.Mutex
	out   io.Writer
	color bool
	now   func() time.Time
}

func newUI() *ui {
	color := term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == ""
	// The legacy Windows console prints escape sequences literally.
	if runtime.GOOS == "windows" && os.Getenv("WT_SESSION") == "" && os.Getenv("TERM") == "" {
		color = false
	}
	return &ui{out: os.Stdout, color: color, now: time.Now}
}

func (u *ui) connected(url, local string) {
	u.printf("%s  %s -> %s\n", u.paint(green, "online "), u.paint(bold, url), local)
}

func (u *ui) disconnected(err error, retryIn time.Duration) {
	u.printf("%s  %s, retrying in %v\n", u.paint(yellow, "offline"), clean(brief(err)), retryIn.Round(100*time.Millisecond))
}

func (u *ui) localError(err error) {
	u.printf("%s  local app unreachable: %s\n", u.paint(red, "error  "), clean(brief(err)))
}

func (u *ui) request(ev protocol.RequestEvent) {
	color := green
	switch {
	case ev.Status >= 500:
		color = red
	case ev.Status >= 400:
		color = yellow
	case ev.Status >= 300 || ev.Status < 200:
		color = cyan
	}
	u.printf("%s  %-7s %s  %s  %s\n",
		u.paint(dim, u.now().Format(time.TimeOnly)),
		clean(ev.Method),
		u.paint(color, fmt.Sprint(ev.Status)),
		u.paint(dim, fmt.Sprintf("%8s", formatDuration(ev.Duration))),
		clean(ev.Path))
}

func (u *ui) printf(format string, args ...any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fmt.Fprintf(u.out, format, args...)
}

func (u *ui) paint(code, s string) string {
	if !u.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// clean drops control characters, since text from the network must not be able
// to drive the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
}

// brief reduces a nested dial error to its useful innermost part.
func brief(err error) string {
	var op *net.OpError
	if errors.As(err, &op) {
		return op.Error()
	}
	return err.Error()
}

func formatDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond))
	case d < time.Minute:
		return fmt.Sprintf("%.2fs", d.Seconds())
	default:
		return d.Round(time.Second).String()
	}
}
