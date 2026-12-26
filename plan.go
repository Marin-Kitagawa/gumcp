package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type taskKind uint8

const (
	taskFile taskKind = iota
	taskDir
	taskSymlink
)

type task struct {
	Kind         taskKind
	Src          string
	Dst          string
	AbsSrc       string
	AbsDst       string
	Size         int64
	Mode         fs.FileMode
	ModTime      time.Time
	FileIndex    int
	ResumeOffset int64
}

type plan struct {
	Tasks      []task
	TotalBytes int64
	TotalFiles int
	Errors     []error
}

type copyEntry struct {
	src string
	dst string
}

// buildPlan resolves destination semantics and scans all sources to produce
// the list of copy tasks. A returned error is fatal (for example an invalid
// destination); per-source problems are collected in plan.Errors.
func buildPlan(ctx context.Context, opts Options, store *stateStore) (*plan, error) {
	entries, err := resolveEntries(opts)
	if err != nil {
		return nil, err
	}
	p := &planner{
		ctx:         ctx,
		opts:        opts,
		store:       store,
		plan:        &plan{},
		visitedDirs: make(map[string]bool),
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		p.planEntry(entry.src, entry.dst, true)
	}
	return p.plan, nil
}

func resolveEntries(opts Options) ([]copyEntry, error) {
	destInfo, destErr := os.Stat(opts.Dest)
	if destErr != nil && !errors.Is(destErr, fs.ErrNotExist) {
		return nil, fmt.Errorf("cannot access '%s': %w", opts.Dest, destErr)
	}
	destExists := destErr == nil
	destIsDir := destExists && destInfo.IsDir()

	if opts.TargetDir != "" {
		if !destExists {
			return nil, fmt.Errorf("target directory '%s': %w", opts.Dest, destErr)
		}
		if !destIsDir {
			return nil, fmt.Errorf("target '%s' is not a directory", opts.Dest)
		}
	}
	if !opts.NoTargetDir && len(opts.Sources) > 1 && !destIsDir {
		return nil, fmt.Errorf("target '%s' is not a directory", opts.Dest)
	}
	if opts.Dest == "" {
		return nil, fmt.Errorf("missing destination operand")
	}
	if !destExists && (strings.HasSuffix(opts.Dest, "/") || strings.HasSuffix(opts.Dest, string(os.PathSeparator))) {
		return nil, fmt.Errorf("target '%s' is not a directory", opts.Dest)
	}

	intoDir := !opts.NoTargetDir && (opts.TargetDir != "" || destIsDir)
	entries := make([]copyEntry, 0, len(opts.Sources))
	for _, src := range opts.Sources {
		dst := opts.Dest
		if intoDir {
			base := filepath.Base(filepath.Clean(src))
			if base == "." || base == ".." || base == string(os.PathSeparator) || base == "" {
				return nil, fmt.Errorf("cannot copy '%s': invalid source basename", src)
			}
			dst = filepath.Join(opts.Dest, base)
		}
		entries = append(entries, copyEntry{src: src, dst: dst})
	}
	return entries, nil
}

type planner struct {
	ctx         context.Context
	opts        Options
	store       *stateStore
	plan        *plan
	visitedDirs map[string]bool
}

func (p *planner) addError(err error) {
	if err != nil {
		p.plan.Errors = append(p.plan.Errors, err)
	}
}

func (p *planner) planEntry(src, dst string, topLevel bool) {
	if p.ctx.Err() != nil {
		return
	}
	linfo, err := os.Lstat(src)
	if err != nil {
		p.addError(fmt.Errorf("cannot stat '%s': %w", src, err))
		return
	}

	follow := p.opts.Dereference || (topLevel && !p.opts.Recursive && !p.opts.NoDereference)
	if linfo.Mode()&os.ModeSymlink != 0 && follow {
		info, err := os.Stat(src)
		if err != nil {
			p.addError(fmt.Errorf("cannot stat '%s': %w", src, err))
			return
		}
		switch {
		case info.IsDir():
			if !p.opts.Recursive {
				p.addError(fmt.Errorf("-r not specified; omitting directory '%s'", src))
				return
			}
			p.planDir(src, dst, info)
		case info.Mode().IsRegular():
			p.planFile(src, dst, info)
		default:
			p.addError(fmt.Errorf("cannot copy '%s': unsupported file type", src))
		}
		return
	}

	switch {
	case linfo.IsDir():
		if !p.opts.Recursive {
			p.addError(fmt.Errorf("-r not specified; omitting directory '%s'", src))
			return
		}
		p.planDir(src, dst, linfo)
	case linfo.Mode()&os.ModeSymlink != 0:
		p.planSymlink(src, dst, linfo)
	case linfo.Mode().IsRegular():
		p.planFile(src, dst, linfo)
	default:
		p.addError(fmt.Errorf("cannot copy '%s': unsupported file type", src))
	}
}

func (p *planner) planDir(src, dst string, info fs.FileInfo) {
	if p.ctx.Err() != nil {
		return
	}
	srcAbs, err := filepath.Abs(src)
	if err != nil {
		p.addError(fmt.Errorf("cannot resolve '%s': %w", src, err))
		return
	}
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		p.addError(fmt.Errorf("cannot resolve '%s': %w", dst, err))
		return
	}
	if isSameOrSubpath(srcAbs, dstAbs) {
		p.addError(fmt.Errorf("cannot copy a directory, '%s', into itself, '%s'", src, dst))
		return
	}

	if p.opts.Dereference {
		if real, err := filepath.EvalSymlinks(src); err == nil {
			if p.visitedDirs[real] {
				p.addError(fmt.Errorf("symlink cycle detected at '%s'", src))
				return
			}
			p.visitedDirs[real] = true
			defer delete(p.visitedDirs, real)
		}
	}

	p.plan.Tasks = append(p.plan.Tasks, task{
		Kind:    taskDir,
		Src:     src,
		Dst:     dst,
		AbsSrc:  srcAbs,
		AbsDst:  dstAbs,
		Mode:    info.Mode().Perm(),
		ModTime: info.ModTime(),
	})

	entries, err := os.ReadDir(src)
	if err != nil {
		p.addError(fmt.Errorf("cannot read directory '%s': %w", src, err))
		return
	}
	for _, entry := range entries {
		if p.ctx.Err() != nil {
			return
		}
		p.planEntry(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name()), false)
	}
}

func (p *planner) planFile(src, dst string, info fs.FileInfo) {
	if p.ctx.Err() != nil {
		return
	}
	if p.opts.NoClobber {
		if _, err := os.Lstat(dst); err == nil {
			return
		} else if !errors.Is(err, fs.ErrNotExist) {
			p.addError(fmt.Errorf("cannot access '%s': %w", dst, err))
			return
		}
	}
	if dstInfo, err := os.Stat(dst); err == nil && os.SameFile(info, dstInfo) {
		p.addError(fmt.Errorf("'%s' and '%s' are the same file", src, dst))
		return
	}
	srcAbs, err := filepath.Abs(src)
	if err != nil {
		p.addError(fmt.Errorf("cannot resolve '%s': %w", src, err))
		return
	}
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		p.addError(fmt.Errorf("cannot resolve '%s': %w", dst, err))
		return
	}

	t := task{
		Kind:      taskFile,
		Src:       src,
		Dst:       dst,
		AbsSrc:    srcAbs,
		AbsDst:    dstAbs,
		Size:      info.Size(),
		Mode:      info.Mode().Perm(),
		ModTime:   info.ModTime(),
		FileIndex: p.plan.TotalFiles + 1,
	}
	if !p.opts.NoResume {
		if offset, ok := p.store.resumeOffset(srcAbs, dstAbs, info); ok {
			t.ResumeOffset = offset
		}
	}
	p.plan.Tasks = append(p.plan.Tasks, t)
	p.plan.TotalFiles++
	p.plan.TotalBytes += info.Size()
}

func (p *planner) planSymlink(src, dst string, info fs.FileInfo) {
	if p.ctx.Err() != nil {
		return
	}
	if p.opts.NoClobber {
		if _, err := os.Lstat(dst); err == nil {
			return
		} else if !errors.Is(err, fs.ErrNotExist) {
			p.addError(fmt.Errorf("cannot access '%s': %w", dst, err))
			return
		}
	}
	if dstInfo, err := os.Lstat(dst); err == nil && os.SameFile(info, dstInfo) {
		p.addError(fmt.Errorf("'%s' and '%s' are the same file", src, dst))
		return
	}
	srcAbs, err := filepath.Abs(src)
	if err != nil {
		p.addError(fmt.Errorf("cannot resolve '%s': %w", src, err))
		return
	}
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		p.addError(fmt.Errorf("cannot resolve '%s': %w", dst, err))
		return
	}
	p.plan.Tasks = append(p.plan.Tasks, task{
		Kind:    taskSymlink,
		Src:     src,
		Dst:     dst,
		AbsSrc:  srcAbs,
		AbsDst:  dstAbs,
		Mode:    info.Mode(),
		ModTime: info.ModTime(),
	})
}

// isSameOrSubpath reports whether child is parent itself or lies beneath it.
func isSameOrSubpath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}
