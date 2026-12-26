package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"
)

// These variables can be adjusted by tests to exercise cancellation and
// chunked copies with small files.
var (
	copyChunkSize        = 4 << 20
	progressEmitInterval = 40 * time.Millisecond
)

type event interface {
	isEvent()
}

type planEvent struct {
	TotalBytes int64
	TotalFiles int
}

type fileStartEvent struct {
	Src          string
	Dst          string
	Size         int64
	ResumeOffset int64
	FileIndex    int
	OverallBytes int64
	RunBytes     int64
}

type copyProgressEvent struct {
	OverallBytes int64
	FileBytes    int64
	RunBytes     int64
}

type fileDoneEvent struct {
	Src          string
	Dst          string
	Size         int64
	FileBytes    int64
	OverallBytes int64
	RunBytes     int64
	Resumed      bool
}

type errorEvent struct {
	Err error
}

type warningEvent struct {
	Err error
}

type verboseEvent struct {
	Line string
}

type doneEvent struct {
	Elapsed      time.Duration
	FilesCopied  int
	BytesCopied  int64
	ResumedBytes int64
	OverallBytes int64
	RunBytes     int64
	Errors       int
	Warnings     int
	Cancelled    bool
}

func (planEvent) isEvent()         {}
func (fileStartEvent) isEvent()    {}
func (copyProgressEvent) isEvent() {}
func (fileDoneEvent) isEvent()     {}
func (errorEvent) isEvent()        {}
func (warningEvent) isEvent()      {}
func (verboseEvent) isEvent()      {}
func (doneEvent) isEvent()         {}

type emitter func(event)

// Result is filled by the copy engine and read after the UI has stopped.
type Result struct {
	FilesCopied  int
	BytesCopied  int64
	ResumedBytes int64
	OverallBytes int64
	RunBytes     int64
	Errors       []error
	Warnings     []error
	Cancelled    bool
	Elapsed      time.Duration
}

type engine struct {
	ctx      context.Context
	opts     Options
	store    *stateStore
	result   *Result
	emit     emitter
	buf      []byte
	overall  int64
	runBytes int64
}

func engineRun(ctx context.Context, opts Options, store *stateStore, result *Result, emit emitter) {
	start := time.Now()
	e := &engine{
		ctx:    ctx,
		opts:   opts,
		store:  store,
		result: result,
		emit:   emit,
		buf:    make([]byte, copyChunkSize),
	}
	e.run()
	result.Elapsed = time.Since(start)
	result.OverallBytes = e.overall
	result.RunBytes = e.runBytes
	emit(doneEvent{
		Elapsed:      result.Elapsed,
		FilesCopied:  result.FilesCopied,
		BytesCopied:  result.BytesCopied,
		ResumedBytes: result.ResumedBytes,
		OverallBytes: result.OverallBytes,
		RunBytes:     result.RunBytes,
		Errors:       len(result.Errors),
		Warnings:     len(result.Warnings),
		Cancelled:    result.Cancelled,
	})
}

func (e *engine) addError(err error) {
	if err == nil {
		return
	}
	e.result.Errors = append(e.result.Errors, err)
	e.emit(errorEvent{Err: err})
}

func (e *engine) addWarning(err error) {
	if err == nil {
		return
	}
	e.result.Warnings = append(e.result.Warnings, err)
	e.emit(warningEvent{Err: err})
}

func (e *engine) run() {
	p, err := buildPlan(e.ctx, e.opts, e.store)
	if err != nil {
		e.addError(err)
		return
	}
	for _, planErr := range p.Errors {
		e.addError(planErr)
	}
	e.emit(planEvent{TotalBytes: p.TotalBytes, TotalFiles: p.TotalFiles})
	if e.ctx.Err() != nil {
		e.result.Cancelled = true
		return
	}

	for i := range p.Tasks {
		if e.ctx.Err() != nil {
			e.result.Cancelled = true
			return
		}
		t := &p.Tasks[i]
		switch t.Kind {
		case taskDir:
			if err := e.copyDir(t); err != nil {
				if e.ctx.Err() != nil {
					e.result.Cancelled = true
					return
				}
				e.addError(err)
			}
		case taskSymlink:
			if err := e.copySymlink(t); err != nil {
				if e.ctx.Err() != nil {
					e.result.Cancelled = true
					return
				}
				e.addError(err)
				continue
			}
			if e.opts.Verbose {
				e.emit(verboseEvent{Line: fmt.Sprintf("'%s' -> '%s'", t.Src, t.Dst)})
			}
		case taskFile:
			if err := e.copyFile(t); err != nil {
				if errors.Is(err, context.Canceled) || e.ctx.Err() != nil {
					e.result.Cancelled = true
					return
				}
				e.addError(fmt.Errorf("cannot copy '%s' to '%s': %w", t.Src, t.Dst, err))
				continue
			}
			if e.opts.Verbose {
				e.emit(verboseEvent{Line: fmt.Sprintf("'%s' -> '%s'", t.Src, t.Dst)})
			}
		}
	}

	if e.ctx.Err() != nil {
		e.result.Cancelled = true
		return
	}
	if e.opts.Preserve {
		e.applyDirMetadata(p.Tasks)
	}
}

func (e *engine) copyDir(t *task) error {
	info, err := os.Stat(t.Dst)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("cannot overwrite non-directory '%s' with directory '%s'", t.Dst, t.Src)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cannot access '%s': %w", t.Dst, err)
	}
	if err := os.Mkdir(t.Dst, t.Mode); err != nil {
		return fmt.Errorf("cannot create directory '%s': %w", t.Dst, err)
	}
	return nil
}

func (e *engine) copySymlink(t *task) error {
	target, err := os.Readlink(t.Src)
	if err != nil {
		return fmt.Errorf("cannot read symbolic link '%s': %w", t.Src, err)
	}
	if info, err := os.Lstat(t.Dst); err == nil {
		if info.IsDir() {
			return fmt.Errorf("cannot overwrite directory '%s' with non-directory", t.Dst)
		}
		if err := os.Remove(t.Dst); err != nil {
			return fmt.Errorf("cannot remove '%s': %w", t.Dst, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cannot access '%s': %w", t.Dst, err)
	}
	if err := os.Symlink(target, t.Dst); err != nil {
		return fmt.Errorf("cannot create symbolic link '%s': %w", t.Dst, err)
	}
	return nil
}

// resolveResumeOffset re-validates the destination against the state observed
// during planning. If anything changed, the copy safely starts from scratch.
func (e *engine) resolveResumeOffset(t *task) int64 {
	if e.opts.NoResume || t.ResumeOffset <= 0 {
		return 0
	}
	info, err := os.Lstat(t.Dst)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	if info.Size() != t.ResumeOffset {
		return 0
	}
	return info.Size()
}

func (e *engine) copyFile(t *task) error {
	src, err := os.Open(t.Src)
	if err != nil {
		return err
	}
	defer src.Close()

	info, err := src.Stat()
	if err != nil {
		return err
	}
	if info.Size() != t.Size || info.ModTime().UnixNano() != t.ModTime.UnixNano() {
		return fmt.Errorf("source file changed during copy")
	}

	offset := e.resolveResumeOffset(t)
	if offset > 0 {
		e.overall += offset
		e.result.ResumedBytes += offset
	}
	e.emit(fileStartEvent{
		Src:          t.Src,
		Dst:          t.Dst,
		Size:         t.Size,
		ResumeOffset: offset,
		FileIndex:    t.FileIndex,
		OverallBytes: e.overall,
		RunBytes:     e.runBytes,
	})

	// The previous run already copied every byte; just finish metadata.
	if offset == t.Size && t.Size > 0 {
		if err := e.finalizeFile(t); err != nil {
			return err
		}
		e.removeState(t)
		e.result.FilesCopied++
		e.result.BytesCopied += t.Size
		e.emit(fileDoneEvent{
			Src:          t.Src,
			Dst:          t.Dst,
			Size:         t.Size,
			FileBytes:    offset,
			OverallBytes: e.overall,
			RunBytes:     e.runBytes,
			Resumed:      true,
		})
		return nil
	}

	var dst *os.File
	if offset > 0 {
		dst, err = os.OpenFile(t.Dst, os.O_WRONLY|os.O_APPEND, 0)
	} else {
		dst, err = os.OpenFile(t.Dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, t.Mode)
	}
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = dst.Close()
		}
	}()

	if offset > 0 {
		if _, err := src.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		if dstInfo, err := dst.Stat(); err != nil {
			return err
		} else if dstInfo.Size() != offset {
			return fmt.Errorf("destination changed while resuming")
		}
	}

	if !e.opts.NoResume {
		if err := e.store.save(stateForTask(t.AbsSrc, t.AbsDst, t.Size, t.ModTime)); err != nil {
			e.addWarning(fmt.Errorf("cannot save resume state for '%s': %w", t.Dst, err))
		}
	}

	written := offset
	lastEmit := time.Now()
	emitProgress := func(force bool) {
		now := time.Now()
		if force || now.Sub(lastEmit) >= progressEmitInterval {
			e.emit(copyProgressEvent{
				OverallBytes: e.overall,
				FileBytes:    written,
				RunBytes:     e.runBytes,
			})
			lastEmit = now
		}
	}

	for written < t.Size {
		if err := e.ctx.Err(); err != nil {
			emitProgress(true)
			_ = dst.Close()
			closed = true
			return err
		}
		chunk := int64(len(e.buf))
		if remaining := t.Size - written; remaining < chunk {
			chunk = remaining
		}
		nr, rerr := src.Read(e.buf[:chunk])
		if nr > 0 {
			nw, werr := dst.Write(e.buf[:nr])
			if nw > 0 {
				written += int64(nw)
				e.overall += int64(nw)
				e.runBytes += int64(nw)
				emitProgress(false)
			}
			if werr != nil {
				emitProgress(true)
				return werr
			}
			if nw != nr {
				emitProgress(true)
				return io.ErrShortWrite
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			emitProgress(true)
			return rerr
		}
	}
	if written < t.Size {
		emitProgress(true)
		return fmt.Errorf("source file shrank while copying")
	}

	emitProgress(true)
	if err := dst.Close(); err != nil {
		closed = true
		return err
	}
	closed = true

	if err := e.finalizeFile(t); err != nil {
		return err
	}
	e.removeState(t)
	e.result.FilesCopied++
	e.result.BytesCopied += t.Size
	e.emit(fileDoneEvent{
		Src:          t.Src,
		Dst:          t.Dst,
		Size:         t.Size,
		FileBytes:    written,
		OverallBytes: e.overall,
		RunBytes:     e.runBytes,
		Resumed:      offset > 0,
	})
	return nil
}

func (e *engine) finalizeFile(t *task) error {
	if !e.opts.Preserve {
		return nil
	}
	if err := os.Chmod(t.Dst, t.Mode); err != nil {
		return err
	}
	return os.Chtimes(t.Dst, t.ModTime, t.ModTime)
}

func (e *engine) removeState(t *task) {
	if e.opts.NoResume {
		return
	}
	if err := e.store.remove(t.AbsDst); err != nil {
		e.addWarning(fmt.Errorf("cannot remove resume state for '%s': %w", t.Dst, err))
	}
}

func (e *engine) applyDirMetadata(tasks []task) {
	for i := len(tasks) - 1; i >= 0; i-- {
		if e.ctx.Err() != nil {
			return
		}
		t := tasks[i]
		if t.Kind != taskDir {
			continue
		}
		if err := os.Chmod(t.Dst, t.Mode); err != nil {
			e.addError(fmt.Errorf("preserving permissions for '%s': %w", t.Dst, err))
			continue
		}
		if err := os.Chtimes(t.Dst, t.ModTime, t.ModTime); err != nil {
			e.addError(fmt.Errorf("preserving timestamps for '%s': %w", t.Dst, err))
		}
	}
}
