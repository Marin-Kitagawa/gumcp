package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const resumeStateVersion = 1

// resumeState describes an in-progress copy of one file. It is stored next to
// the destination's hashed key in the gumcp state directory. The amount of
// data already copied is inferred from the destination file's size.
type resumeState struct {
	Version   int    `json:"version"`
	Source    string `json:"source"`
	Dest      string `json:"dest"`
	Size      int64  `json:"size"`
	ModTimeNS int64  `json:"mod_time_ns"`
}

// stateStore manages resume metadata files in a directory.
type stateStore struct {
	dir string
}

func defaultStateDir() string {
	if runtime.GOOS != "windows" {
		if stateHome := os.Getenv("XDG_STATE_HOME"); stateHome != "" {
			return filepath.Join(stateHome, "gumcp")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".local", "state", "gumcp")
		}
	}
	if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
		return filepath.Join(cacheDir, "gumcp")
	}
	return filepath.Join(os.TempDir(), "gumcp-state")
}

func newStateStore(dir string) *stateStore {
	if dir == "" {
		dir = defaultStateDir()
	}
	return &stateStore{dir: dir}
}

func stateKey(destAbs string) string {
	sum := sha256.Sum256([]byte(destAbs))
	return hex.EncodeToString(sum[:])
}

func (s *stateStore) statePath(destAbs string) string {
	return filepath.Join(s.dir, stateKey(destAbs)+".json")
}

func (s *stateStore) load(destAbs string) (resumeState, error) {
	var st resumeState
	data, err := os.ReadFile(s.statePath(destAbs))
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, fmt.Errorf("invalid resume state: %w", err)
	}
	if st.Version != resumeStateVersion {
		return st, fmt.Errorf("unsupported resume state version %d", st.Version)
	}
	return st, nil
}

func (s *stateStore) save(st resumeState) error {
	st.Version = resumeStateVersion
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(s.dir, ".state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	dest := s.statePath(st.Dest)
	if err := os.Rename(tmpName, dest); err != nil {
		// On some platforms renaming over an existing file can fail.
		if removeErr := os.Remove(dest); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			return err
		}
		if err := os.Rename(tmpName, dest); err != nil {
			return err
		}
	}
	cleanup = false
	return nil
}

func (s *stateStore) remove(destAbs string) error {
	err := os.Remove(s.statePath(destAbs))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// resumeOffset returns the number of bytes already present at dest that can
// safely be reused from an interrupted copy of info.
func (s *stateStore) resumeOffset(srcAbs, destAbs string, info fs.FileInfo) (int64, bool) {
	st, err := s.load(destAbs)
	if err != nil {
		return 0, false
	}
	if st.Source != srcAbs || st.Dest != destAbs {
		return 0, false
	}
	if st.Size != info.Size() || st.ModTimeNS != info.ModTime().UnixNano() {
		return 0, false
	}

	destInfo, err := os.Lstat(destAbs)
	if err != nil || !destInfo.Mode().IsRegular() {
		return 0, false
	}
	size := destInfo.Size()
	if size <= 0 || size > info.Size() {
		return 0, false
	}
	return size, true
}

func stateForTask(srcAbs, destAbs string, size int64, modTime time.Time) resumeState {
	return resumeState{
		Version:   resumeStateVersion,
		Source:    srcAbs,
		Dest:      destAbs,
		Size:      size,
		ModTimeNS: modTime.UnixNano(),
	}
}
