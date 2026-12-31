package plugin

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Check close even on a failed write or sync. Some filesystems defer a
// write failure until the last reference to the file is closed.
func finishFile(f interface {
	Sync() error
	io.Closer
}, writeErr error) error {
	if writeErr == nil {
		writeErr = f.Sync()
	}
	return errors.Join(writeErr, f.Close())
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	info, err := dir.Stat()
	if err == nil && !info.IsDir() {
		err = &os.PathError{Op: "sync directory", Path: path, Err: os.ErrInvalid}
	}
	if err == nil {
		err = dir.Sync()
		if unsupportedDirSync(err) {
			err = nil
		}
	}
	return errors.Join(err, dir.Close())
}

// Persist newly created directory entries up to the first existing parent.
func ensureDir(path string, mode os.FileMode) error {
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err == nil {
		if !info.IsDir() {
			return &os.PathError{Op: "mkdir", Path: path, Err: os.ErrExist}
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return os.ErrNotExist
	}
	if err := ensureDir(parent, mode); err != nil {
		return err
	}
	if err := os.Mkdir(path, mode); err != nil && !os.IsExist(err) {
		return err
	}
	return syncDir(parent)
}

// Write all files first, then persist directory entries from the leaves
// up to and including the parent of the extraction root.
func syncTree(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(path string, e os.DirEntry, err error) error {
		if err == nil && e.IsDir() {
			dirs = append(dirs, path)
		}
		return err
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := syncDir(dirs[i]); err != nil {
			return err
		}
	}
	return syncDir(filepath.Dir(root))
}

func syncRename(from, to string) error {
	src, dst := filepath.Dir(from), filepath.Dir(to)
	if src == dst {
		return syncDir(dst)
	}
	return errors.Join(syncDir(dst), syncDir(src))
}

func moveDurably(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	return syncRename(from, to)
}

func removeRecord(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// A missing source is valid during replay. Do not mistake a missing
// destination parent or a failed sync for an already-completed rename.
func moveIfPresent(from, to string) error {
	if _, err := os.Lstat(from); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return moveDurably(from, to)
}
