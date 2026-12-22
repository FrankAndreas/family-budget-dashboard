// Package pdf reads PDF receipts with Poppler's tools, one short process at a time: a broken or hostile file can't take
// the app down, and the memory goes back when the process ends. Each runs in a process group of its own, with a time
// limit, a limit on its output and its memory, and an environment without the app's secrets. The file goes in through
// stdin; nothing is written to disk.
package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultTimeout = 30 * time.Second
	defaultOutput  = 8 << 20
	// maxMemory is a tool's address space: enough for any receipt, not enough to make the machine swap
	maxMemory = 1 << 30
	// dpi is what pages are drawn at, as in receipt_files.py
	dpi = 150
)

// ErrUnreadable: Poppler can't read the file, or not within its limits.
var ErrUnreadable = errors.New("pdf: unreadable")

var (
	// ErrTooSlow is an ErrUnreadable of time or size: trying another way would only cost the same again.
	ErrTooSlow = fmt.Errorf("%w: over a limit", ErrUnreadable)
	// ErrForbidden is an ErrUnreadable of a file that forbids taking its text.
	ErrForbidden = fmt.Errorf("%w: not permitted", ErrUnreadable)
	errStopped   = errors.New("pdf: the app is stopping")
)

// Reader runs the tools. The zero value has the usual limits.
type Reader struct {
	// Timeout is how long one tool may take (0: 30 s), MaxOutput how much it may write (0: 8 MiB).
	Timeout   time.Duration
	MaxOutput int64

	mu      sync.Mutex
	running map[int]bool // process groups
	stopped bool
}

// Default is the app's reader; Stop it before the app exits.
var Default = &Reader{}

// slot is held while a tool runs: one PDF at a time, on a small machine.
var slot = make(chan struct{}, 1)

// Stop kills every tool that runs, and no further one starts.
func (r *Reader) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	for group := range r.running {
		kill(group)
	}
}

func kill(group int) { _ = syscall.Kill(-group, syscall.SIGKILL) }

// Text is the text of the first pages, in the layout of the page (columns side by side).
func (r *Reader) Text(ctx context.Context, data []byte, pages int) (string, error) {
	out, err := r.run(ctx, data, "pdftotext", "-layout", "-enc", "UTF-8", "-l", strconv.Itoa(pages), "-", "-")
	return strings.ToValidUTF8(string(out), "\uFFFD"), err
}

var (
	pageCount = regexp.MustCompile(`(?m)^Pages: +(\d+)$`)
	pageSize  = regexp.MustCompile(`(?m)^Page +(\d+) size: +([0-9.e+]+) x ([0-9.e+]+) pts`)
)

// sizes are the long sides of the first pages, in points (0: unknown). pdfinfo prints the file's own title and the like
// before them, as they are: of each line the last one counts.
func sizes(info string, pages int) []float64 {
	counts := pageCount.FindAllStringSubmatch(info, -1)
	if counts == nil {
		return nil
	}
	count, err := strconv.Atoi(counts[len(counts)-1][1])
	if err != nil {
		count = pages
	}
	out := make([]float64, max(0, min(count, pages)))
	for _, found := range pageSize.FindAllStringSubmatch(info, -1) {
		n, _ := strconv.Atoi(found[1])
		width, errWidth := strconv.ParseFloat(found[2], 64)
		height, errHeight := strconv.ParseFloat(found[3], 64)
		if n >= 1 && n <= len(out) && errWidth == nil && errHeight == nil {
			out[n-1] = max(width, height)
		}
	}
	return out
}

// Pages are the first pages as JPEG pictures of quality 85, at 150 dpi, a larger page shrunk to maxSide.
func (r *Reader) Pages(ctx context.Context, data []byte, pages, maxSide int) ([][]byte, error) {
	info, err := r.run(ctx, data, "pdfinfo", "-f", "1", "-l", strconv.Itoa(pages), "-")
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for i, long := range sizes(string(info), pages) {
		page := strconv.Itoa(i + 1)
		args := []string{"-jpeg", "-jpegopt", "quality=85", "-cropbox", "-f", page, "-l", page, "-singlefile"}
		if long > 0 && long*dpi/72 <= float64(maxSide) {
			args = append(args, "-r", strconv.Itoa(dpi))
		} else {
			args = append(args, "-scale-to", strconv.Itoa(maxSide))
		}
		picture, err := r.run(ctx, data, "pdftoppm", append(args, "-")...)
		if err != nil {
			return nil, err
		}
		if len(picture) == 0 {
			return nil, ErrUnreadable
		}
		out = append(out, picture)
	}
	if len(out) == 0 {
		return nil, ErrUnreadable
	}
	return out, nil
}

// limited keeps at most max bytes, and ends the tool when it writes more.
type limited struct {
	// Not embedded: io.Copy would take bytes.Buffer's ReadFrom, past Write and its limit
	buf  bytes.Buffer
	max  int64
	full func()
	over bool
}

// Write implements io.Writer.
func (l *limited) Write(p []byte) (int, error) {
	if int64(l.buf.Len()+len(p)) > l.max {
		l.over = true
		l.full()
		return 0, ErrTooSlow
	}
	return l.buf.Write(p)
}

// run is one tool on the file, in the slot: it waits for it or leaves with ctx's error.
func (r *Reader) run(ctx context.Context, data []byte, name string, args ...string) ([]byte, error) {
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-slot }()
	// A tool that isn't installed is the app's mistake, not the file's
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("pdf: %w", err)
	}
	timeout, most := r.Timeout, r.MaxOutput
	if timeout == 0 {
		timeout = defaultTimeout
	}
	if most == 0 {
		most = defaultOutput
	}
	limit, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(limit, "prlimit", append([]string{"--as=" + strconv.Itoa(maxMemory), "--", path}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "HOME=/tmp"}
	cmd.Dir = "/"
	cmd.Stdin = bytes.NewReader(data)
	out := &limited{max: most, full: cancel}
	cmd.Stdout = out
	// Pdeathsig: should the app die without a word, the tool dies too
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error { kill(cmd.Process.Pid); return nil }
	cmd.WaitDelay = time.Second
	// Pdeathsig fires when the thread that started the process ends: keep it
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := r.start(cmd); err != nil {
		return nil, err
	}
	err = cmd.Wait()
	group := cmd.Process.Pid
	// Whatever the tool left behind in its group goes too
	kill(group)
	r.mu.Lock()
	delete(r.running, group)
	stopped := r.stopped
	r.mu.Unlock()
	var exit *exec.ExitError
	switch {
	case stopped:
		return nil, errStopped
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case out.over || limit.Err() != nil:
		return nil, ErrTooSlow
	case errors.As(err, &exit) && exit.ExitCode() == 3 && name == "pdftotext":
		return nil, ErrForbidden
	case err != nil:
		return nil, ErrUnreadable
	}
	return out.buf.Bytes(), nil
}

// start starts the tool and notes it, so that Stop finds it.
func (r *Reader) start(cmd *exec.Cmd) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return errStopped
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("pdf: %w", err)
	}
	if r.running == nil {
		r.running = map[int]bool{}
	}
	r.running[cmd.Process.Pid] = true
	return nil
}
