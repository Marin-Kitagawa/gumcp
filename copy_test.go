package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
)

func runQuiet(opts Options) *Result {
	if opts.StateDir == "" {
		opts.StateDir = os.TempDir()
	}
	result := &Result{}
	store := newStateStore(opts.StateDir)
	engineRun(context.Background(), opts, store, result, func(event) {})
	return result
}

func writeTestFile(t *testing.T, path string, data []byte, perm fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatal(err)
	}
}

func verifyContent(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s content mismatch: got %d bytes, want %d bytes", path, len(got), len(want))
	}
}

func TestCopyFileAndStateCleanup(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	src := filepath.Join(dir, "source.bin")
	dst := filepath.Join(dir, "dest.bin")
	data := bytes.Repeat([]byte("gumcp-resume-test-"), 1024)
	writeTestFile(t, src, data, 0o644)

	result := runQuiet(Options{Sources: []string{src}, Dest: dst, StateDir: stateDir})
	if result.Cancelled || len(result.Errors) != 0 {
		t.Fatalf("unexpected result: cancelled=%v errors=%v", result.Cancelled, result.Errors)
	}
	if result.FilesCopied != 1 || result.BytesCopied != int64(len(data)) {
		t.Fatalf("unexpected counters: %+v", result)
	}
	verifyContent(t, dst, data)
	if _, err := os.Stat(newStateStore(stateDir).statePath(dst)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("state file should be removed after success, stat err = %v", err)
	}
}

func TestCopyMultipleSourcesIntoDirectory(t *testing.T) {
	dir := t.TempDir()
	destDir := filepath.Join(dir, "out")
	if err := os.Mkdir(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcA := filepath.Join(dir, "a", "one.txt")
	srcB := filepath.Join(dir, "b", "two.txt")
	writeTestFile(t, srcA, []byte("one"), 0o644)
	writeTestFile(t, srcB, []byte("two"), 0o644)

	result := runQuiet(Options{
		Sources:  []string{srcA, srcB},
		Dest:     destDir,
		StateDir: filepath.Join(dir, "state"),
	})
	if len(result.Errors) != 0 || result.FilesCopied != 2 {
		t.Fatalf("unexpected result: %+v", result)
	}
	verifyContent(t, filepath.Join(destDir, "one.txt"), []byte("one"))
	verifyContent(t, filepath.Join(destDir, "two.txt"), []byte("two"))
}

func TestTargetDirectoryOption(t *testing.T) {
	dir := t.TempDir()
	destDir := filepath.Join(dir, "out")
	if err := os.Mkdir(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "file.txt")
	writeTestFile(t, src, []byte("target"), 0o644)

	result := runQuiet(Options{
		Sources:   []string{src},
		Dest:      destDir,
		TargetDir: destDir,
		StateDir:  filepath.Join(dir, "state"),
	})
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	verifyContent(t, filepath.Join(destDir, "file.txt"), []byte("target"))
}

func TestMultipleSourcesRequireDirectory(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	writeTestFile(t, a, []byte("a"), 0o644)
	writeTestFile(t, b, []byte("b"), 0o644)

	_, err := parseArgs([]string{a, b, filepath.Join(dir, "notdir")})
	if err != nil {
		t.Fatal(err)
	}
	opts, _ := parseArgs([]string{a, b, filepath.Join(dir, "notdir")})
	p, err := buildPlan(context.Background(), opts, newStateStore(filepath.Join(dir, "state")))
	if err == nil || p != nil {
		t.Fatalf("expected fatal directory error, got plan=%v err=%v", p, err)
	}
}

func TestRecursiveCopyPreservesContentAndMetadata(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	dstDir := filepath.Join(dir, "dst")
	writeTestFile(t, filepath.Join(srcDir, "root.txt"), []byte("root"), 0o644)
	writeTestFile(t, filepath.Join(srcDir, "sub", "nested.txt"), []byte("nested"), 0o644)
	writeTestFile(t, filepath.Join(srcDir, "run.sh"), []byte("#!/bin/sh\n"), 0o755)
	modTime := time.Unix(1700000000, 0)
	linkCreated := os.Symlink("root.txt", filepath.Join(srcDir, "link.txt")) == nil
	if err := os.Chtimes(filepath.Join(srcDir, "root.txt"), modTime, modTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(srcDir, modTime, modTime); err != nil {
		t.Fatal(err)
	}

	result := runQuiet(Options{
		Sources:   []string{srcDir},
		Dest:      dstDir,
		Recursive: true,
		Preserve:  true,
		StateDir:  filepath.Join(dir, "state"),
	})
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	verifyContent(t, filepath.Join(dstDir, "root.txt"), []byte("root"))
	verifyContent(t, filepath.Join(dstDir, "sub", "nested.txt"), []byte("nested"))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dstDir, "run.sh"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Fatalf("executable mode not preserved: %v", info.Mode().Perm())
		}
		rootInfo, err := os.Stat(filepath.Join(dstDir, "root.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if !rootInfo.ModTime().Equal(modTime) {
			t.Fatalf("file mtime not preserved: got %v want %v", rootInfo.ModTime(), modTime)
		}
		dirInfo, err := os.Stat(dstDir)
		if err != nil {
			t.Fatal(err)
		}
		if !dirInfo.ModTime().Equal(modTime) {
			t.Fatalf("directory mtime not preserved: got %v want %v", dirInfo.ModTime(), modTime)
		}
	}
	if linkCreated {
		linkPath := filepath.Join(dstDir, "link.txt")
		info, err := os.Lstat(linkPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected symlink, got mode %v", info.Mode())
		}
		target, err := os.Readlink(linkPath)
		if err != nil || target != "root.txt" {
			t.Fatalf("symlink target = %q, err = %v", target, err)
		}
	}
}

func TestRecursiveCopyIntoExistingDirectory(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "tree")
	destParent := filepath.Join(dir, "parent")
	writeTestFile(t, filepath.Join(srcDir, "file.txt"), []byte("data"), 0o644)
	if err := os.Mkdir(destParent, 0o755); err != nil {
		t.Fatal(err)
	}

	result := runQuiet(Options{
		Sources:   []string{srcDir},
		Dest:      destParent,
		Recursive: true,
		StateDir:  filepath.Join(dir, "state"),
	})
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	verifyContent(t, filepath.Join(destParent, "tree", "file.txt"), []byte("data"))
}

func TestDereferenceSymlink(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	writeTestFile(t, filepath.Join(srcDir, "real.txt"), []byte("real"), 0o644)
	writeTestFile(t, filepath.Join(srcDir, "sub", "inner.txt"), []byte("inner"), 0o644)
	if err := os.Symlink("real.txt", filepath.Join(srcDir, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("sub", filepath.Join(srcDir, "linkdir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dstDir := filepath.Join(dir, "dst")

	result := runQuiet(Options{
		Sources:     []string{srcDir},
		Dest:        dstDir,
		Recursive:   true,
		Dereference: true,
		StateDir:    filepath.Join(dir, "state"),
	})
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	info, err := os.Lstat(filepath.Join(dstDir, "link.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("expected dereferenced regular file")
	}
	verifyContent(t, filepath.Join(dstDir, "link.txt"), []byte("real"))
	info, err = os.Lstat(filepath.Join(dstDir, "linkdir"))
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatal("expected dereferenced directory")
	}
	verifyContent(t, filepath.Join(dstDir, "linkdir", "inner.txt"), []byte("inner"))
}

func TestResumeAfterInterruption(t *testing.T) {
	oldChunk := copyChunkSize
	oldInterval := progressEmitInterval
	copyChunkSize = 1024
	progressEmitInterval = 0
	defer func() {
		copyChunkSize = oldChunk
		progressEmitInterval = oldInterval
	}()

	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	src := filepath.Join(dir, "source.bin")
	dst := filepath.Join(dir, "dest.bin")
	data := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	writeTestFile(t, src, data, 0o644)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := newStateStore(stateDir)
	result := &Result{}
	emit := func(ev event) {
		if progress, ok := ev.(copyProgressEvent); ok && progress.FileBytes > 0 {
			cancel()
		}
	}
	engineRun(ctx, Options{Sources: []string{src}, Dest: dst, StateDir: stateDir}, store, result, emit)
	if !result.Cancelled {
		t.Fatal("expected copy to be cancelled")
	}
	if len(result.Errors) != 0 {
		t.Fatalf("cancellation should not record errors: %v", result.Errors)
	}
	partialInfo, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if partialInfo.Size() <= 0 || partialInfo.Size() >= int64(len(data)) {
		t.Fatalf("unexpected partial size %d", partialInfo.Size())
	}
	partial := partialInfo.Size()
	dstAbs, _ := filepath.Abs(dst)
	if _, err := os.Stat(store.statePath(dstAbs)); err != nil {
		t.Fatalf("resume state should exist after interruption: %v", err)
	}

	// Restore production settings and run the same command again.
	copyChunkSize = oldChunk
	progressEmitInterval = oldInterval
	result2 := runQuiet(Options{Sources: []string{src}, Dest: dst, StateDir: stateDir})
	if result2.Cancelled || len(result2.Errors) != 0 {
		t.Fatalf("resume failed: %+v", result2)
	}
	if result2.ResumedBytes != partial {
		t.Fatalf("resumed bytes = %d, want %d", result2.ResumedBytes, partial)
	}
	verifyContent(t, dst, data)
	if _, err := os.Stat(store.statePath(dstAbs)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("state file should be removed after resumed completion: %v", err)
	}
}

func TestResumeRejectedWhenSourceChanges(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	src := filepath.Join(dir, "source.bin")
	dst := filepath.Join(dir, "dest.bin")
	oldData := []byte("oldsourcecontent")
	writeTestFile(t, src, oldData, 0o644)
	writeTestFile(t, dst, oldData[:5], 0o644)

	srcInfo, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	srcAbs, _ := filepath.Abs(src)
	dstAbs, _ := filepath.Abs(dst)
	store := newStateStore(stateDir)
	if err := store.save(stateForTask(srcAbs, dstAbs, srcInfo.Size(), srcInfo.ModTime())); err != nil {
		t.Fatal(err)
	}

	newData := []byte("a completely new source file with different content")
	writeTestFile(t, src, newData, 0o644)
	changedTime := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(src, changedTime, changedTime); err != nil {
		t.Fatal(err)
	}

	result := runQuiet(Options{Sources: []string{src}, Dest: dst, StateDir: stateDir})
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if result.ResumedBytes != 0 {
		t.Fatalf("should not resume changed source, resumed=%d", result.ResumedBytes)
	}
	verifyContent(t, dst, newData)
}

func TestNoResumeStartsOver(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	src := filepath.Join(dir, "source.bin")
	dst := filepath.Join(dir, "dest.bin")
	data := bytes.Repeat([]byte("x"), 9000)
	writeTestFile(t, src, data, 0o644)
	writeTestFile(t, dst, data[:100], 0o644)

	srcInfo, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	srcAbs, _ := filepath.Abs(src)
	dstAbs, _ := filepath.Abs(dst)
	store := newStateStore(stateDir)
	if err := store.save(stateForTask(srcAbs, dstAbs, srcInfo.Size(), srcInfo.ModTime())); err != nil {
		t.Fatal(err)
	}

	result := runQuiet(Options{Sources: []string{src}, Dest: dst, StateDir: stateDir, NoResume: true})
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if result.ResumedBytes != 0 {
		t.Fatalf("expected no resume, got %d", result.ResumedBytes)
	}
	verifyContent(t, dst, data)
}

func TestNoClobberSkipsExistingFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.txt")
	dst := filepath.Join(dir, "dest.txt")
	writeTestFile(t, src, []byte("new"), 0o644)
	writeTestFile(t, dst, []byte("keep"), 0o644)

	result := runQuiet(Options{
		Sources:   []string{src},
		Dest:      dst,
		NoClobber: true,
		StateDir:  filepath.Join(dir, "state"),
	})
	if len(result.Errors) != 0 || result.FilesCopied != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
	verifyContent(t, dst, []byte("keep"))
}

func TestCopySameFileFails(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "same.txt")
	writeTestFile(t, src, []byte("same"), 0o644)
	result := runQuiet(Options{Sources: []string{src}, Dest: src, StateDir: filepath.Join(dir, "state")})
	if len(result.Errors) == 0 {
		t.Fatal("expected same-file error")
	}
	verifyContent(t, src, []byte("same"))
}

func TestParseArgs(t *testing.T) {
	opts, err := parseArgs([]string{"-rfvn", "--state-dir=/tmp/state", "a", "b", "dest"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Recursive || !opts.Force || !opts.Verbose || !opts.NoClobber {
		t.Fatalf("flags not parsed: %+v", opts)
	}
	if opts.StateDir != "/tmp/state" || len(opts.Sources) != 2 || opts.Dest != "dest" {
		t.Fatalf("operands not parsed: %+v", opts)
	}

	opts, err = parseArgs([]string{"-a", "-t", "target", "one", "two"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Recursive || !opts.Preserve || !opts.NoDereference || opts.TargetDir != "target" || opts.Dest != "target" {
		t.Fatalf("archive/target parsing failed: %+v", opts)
	}

	opts, err = parseArgs([]string{"--", "-weird-name", "dest"})
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.Sources) != 1 || opts.Sources[0] != "-weird-name" || opts.Dest != "dest" {
		t.Fatalf("-- parsing failed: %+v", opts)
	}

	if _, err := parseArgs([]string{"-L", "-P", "a", "b"}); err == nil {
		t.Fatal("expected -L/-P conflict")
	}
	if _, err := parseArgs([]string{"only-one"}); err == nil {
		t.Fatal("expected missing destination error")
	}
	if _, err := parseArgs([]string{"--unknown", "a", "b"}); err == nil {
		t.Fatal("expected unknown flag error")
	}
}

func TestVerboseEvent(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "v.txt")
	dst := filepath.Join(dir, "vdst.txt")
	writeTestFile(t, src, []byte("verbose"), 0o644)

	var lines []string
	result := &Result{}
	engineRun(context.Background(), Options{
		Sources:  []string{src},
		Dest:     dst,
		Verbose:  true,
		StateDir: filepath.Join(dir, "state"),
	}, newStateStore(filepath.Join(dir, "state")), result, func(ev event) {
		if v, ok := ev.(verboseEvent); ok {
			lines = append(lines, v.Line)
		}
	})
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "v.txt") || !strings.Contains(lines[0], "vdst.txt") {
		t.Fatalf("unexpected verbose events: %v", lines)
	}
}

func TestFormatters(t *testing.T) {
	if got := formatBytes(1536); got != "1.50 KB" {
		t.Fatalf("formatBytes(1536) = %q", got)
	}
	if got := formatBytes(0); got != "0 B" {
		t.Fatalf("formatBytes(0) = %q", got)
	}
	if got := truncateLeft("abcdefghij", 5); got != "…ghij" {
		t.Fatalf("truncateLeft = %q", got)
	}
	if got := truncateRight("abcdefghij", 5); got != "abcd…" {
		t.Fatalf("truncateRight = %q", got)
	}
}

func TestDoneViewReservesTrailingLine(t *testing.T) {
	m := newUIModel(nil, nil)
	m.width = 80
	m.phase = phaseDone
	m.result = doneEvent{Elapsed: 2 * time.Second, FilesCopied: 1, BytesCopied: 6}
	view := m.View()
	if !strings.HasSuffix(view.Content, "\n") {
		t.Fatal("finished view should end with a newline so Bubble Tea does not erase the bottom border")
	}
}

func TestUIViewFitsTerminal(t *testing.T) {
	for _, width := range []int{50, 80, 120} {
		m := newUIModel(nil, nil)
		m.width = width
		m.phase = phaseCopying
		m.totalFiles = 3
		m.totalBytes = 2 << 30
		m.currentIndex = 2
		m.currentSrc = "/very/long/path/to/some/archive/with/a/really-long-name.tar.zst"
		m.currentSize = 1 << 30
		m.currentBytes = 700 << 20
		m.currentResume = 200 << 20
		m.currentResumed = true
		m.overallBytes = 1200 << 20
		m.runBytes = 500 << 20
		m.speed = 100 << 20
		maxWidth := width
		for _, line := range strings.Split(m.render(), "\n") {
			if w := lipgloss.Width(line); w > maxWidth {
				t.Fatalf("width %d: line exceeds terminal width (%d > %d): %q", width, w, maxWidth, line)
			}
		}

		m.phase = phaseDone
		m.result = doneEvent{
			Elapsed:     3 * time.Second,
			FilesCopied: 3,
			BytesCopied: 2 << 30,
			Errors:      0,
			Warnings:    0,
		}
		for _, line := range strings.Split(m.render(), "\n") {
			if w := lipgloss.Width(line); w > maxWidth {
				t.Fatalf("done width %d: line exceeds terminal width (%d > %d): %q", width, w, maxWidth, line)
			}
		}
	}
}
