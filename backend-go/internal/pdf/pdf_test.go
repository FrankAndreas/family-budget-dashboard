package pdf_test

// Go only: Poppler's tools never outlive their time, their request or the app, and never fill the memory.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pdf"
)

func standIn(t *testing.T, scripts map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func waitForPID(t *testing.T, file string) int {
	t.Helper()
	for range 200 {
		raw, err := os.ReadFile(file)
		if pid, errNumber := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && errNumber == nil {
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the tool never started")
	return 0
}

func gone(t *testing.T, pid int) {
	t.Helper()
	for range 200 {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if _, after, _ := strings.Cut(string(stat), ") "); err != nil || strings.HasPrefix(after, "Z") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("process %d is still there", pid)
}

func TestTextAndPages(t *testing.T) {
	reader := &pdf.Reader{}
	text, err := reader.Text(t.Context(), apitest.PDFWithText("Brot 3.50", "Zürich (1)"), 5)
	if err != nil || !strings.Contains(text, "Brot 3.50") || !strings.Contains(text, "Zürich (1)") {
		t.Errorf("%q %v", text, err)
	}
	pages, err := reader.Pages(t.Context(), apitest.PDFScanned(3), 2, 1600)
	if err != nil || len(pages) != 2 {
		t.Error(len(pages), err)
	}
}

func TestOneAtATimeAndAWaiterMayLeave(t *testing.T) {
	started := filepath.Join(t.TempDir(), "pid")
	standIn(t, map[string]string{"pdftotext": "echo $$ >> " + started + "; exec sleep 60"})
	reader := &pdf.Reader{Timeout: time.Minute}
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() {
		_, err := reader.Text(ctx, []byte("%PDF-"), 5)
		first <- err
	}()
	pid := waitForPID(t, started)
	waiting, leave := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer leave()
	if _, err := reader.Text(waiting, []byte("%PDF-"), 5); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the second ran beside the first: %v", err)
	}
	// It was never started: a tool killed at its deadline says the same
	if raw, err := os.ReadFile(started); err != nil || len(strings.Fields(string(raw))) != 1 {
		t.Errorf("started %q %v", raw, err)
	}
	// The request is given up: the tool is killed
	cancel()
	select {
	case err := <-first:
		if err == nil {
			t.Error("no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the tool was not killed")
	}
	gone(t, pid)
}

func TestStopKillsWhatRunsAndStartsNothingMore(t *testing.T) {
	started := filepath.Join(t.TempDir(), "pid")
	standIn(t, map[string]string{"pdftotext": "sleep 60 & echo $! > " + started + "; wait"})
	reader := &pdf.Reader{Timeout: time.Minute}
	done := make(chan error, 1)
	go func() {
		_, err := reader.Text(t.Context(), []byte("%PDF-"), 5)
		done <- err
	}()
	pid := waitForPID(t, started)
	reader.Stop()
	// Killed by Stop itself: the app exits right after
	gone(t, pid)
	select {
	case err := <-done:
		if err == nil {
			t.Error("no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
	}
	if _, err := reader.Text(t.Context(), []byte("%PDF-"), 5); err == nil {
		t.Error("ran after the stop")
	}
}

func TestTooMuchOutputAndTooMuchMemoryEndTheTool(t *testing.T) {
	standIn(t, map[string]string{"pdftotext": "exec yes"})
	start := time.Now()
	reader := &pdf.Reader{Timeout: time.Minute, MaxOutput: 1 << 16}
	if text, err := reader.Text(t.Context(), []byte("%PDF-"), 5); !errors.Is(err, pdf.ErrUnreadable) || text != "" {
		t.Error(len(text), err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Error(took)
	}
	// A tool may not take all the memory there is: its address space is bounded
	seen := filepath.Join(t.TempDir(), "limit")
	standIn(t, map[string]string{"pdftotext": "ulimit -v > " + seen})
	if _, err := reader.Text(t.Context(), []byte("%PDF-"), 5); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(seen)
	if kib, errNumber := strconv.Atoi(strings.TrimSpace(string(raw))); err != nil || errNumber != nil || kib > 1<<20 {
		t.Errorf("%q %v", raw, err)
	}
}

// The title is printed by pdfinfo as it is: it must not pass for a page's size.
func TestATitleThatLiesAboutThePages(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	standIn(t, map[string]string{
		"pdfinfo": `printf 'Title:          x\nPage    1 size:  10 x 10 pts\nPages: 9\nPages:          1\n` +
			`Page    1 size:  14400 x 14400 pts\n'`,
		"pdftoppm": `echo "$@" >> ` + calls + `; printf x`,
	})
	pages, err := (&pdf.Reader{}).Pages(t.Context(), []byte("%PDF-"), 5, 1600)
	raw, _ := os.ReadFile(calls)
	if err != nil || len(pages) != 1 || !strings.Contains(string(raw), "-scale-to 1600") {
		t.Errorf("%d %v %q", len(pages), err, raw)
	}
}
