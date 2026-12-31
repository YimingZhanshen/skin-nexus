package plugin

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The lease lives outside the tree: a bundle cannot provide its own lease
// and publishing the root never moves the marker into the live plugin.
type stageLease struct {
	path string
	file *os.File
}

const uploadOwner = "_upload" // inspected ZIP, no trusted plugin name yet

func acquireStage(path string) (*stageLease, error) {
	marker := path + ".lock"
	if fi, err := os.Lstat(marker); err == nil && !fi.Mode().IsRegular() {
		return nil, ErrDigestMismatch
	}
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	locked, err := tryStageLock(f)
	if err != nil || !locked {
		return nil, errors.Join(err, f.Close())
	}
	// A concurrent cleaner may have unlinked the marker while we opened it.
	info, err := f.Stat()
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	current, err := os.Lstat(marker)
	if os.IsNotExist(err) || err == nil && !os.SameFile(current, info) {
		return nil, f.Close()
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return &stageLease{path, f}, nil
}

func (s *stageLease) remove() error {
	err := errors.Join(os.RemoveAll(s.path), s.file.Close())
	if err != nil {
		return err
	}
	if err := os.Remove(s.file.Name()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *stageLease) release() {
	if err := s.remove(); err != nil {
		slog.Warn("plugin: staging cleanup failed", "error", err)
	}
}

func (m *Manager) newStage(owner string) (*stageLease, error) {
	if owner != uploadOwner && !nameRe.MatchString(owner) {
		return nil, ErrInstallBlocked
	}
	root := filepath.Join(m.stateDir(), "staging")
	if fi, err := os.Lstat(root); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, ErrDigestMismatch
	}
	s, err := acquireStage(filepath.Join(root, owner+"."+txID()))
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrInstallBlocked
	}
	if err := os.Mkdir(s.path, 0700); err != nil {
		return nil, errors.Join(err, s.file.Close())
	}
	if err := syncDir(root); err != nil {
		return nil, errors.Join(err, s.remove())
	}
	return s, nil
}

func (m *Manager) stageBytes(data []byte) (string, func(), error) {
	if err := m.ensureInstallDirs(); err != nil {
		return "", nil, err
	}
	s, err := m.newStage(uploadOwner)
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(s.path, "bundle.zip")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, err = f.Write(data)
		err = finishFile(f, err)
	}
	if err != nil {
		return "", nil, errors.Join(err, s.remove())
	}
	return path, s.release, nil
}

var stageID = regexp.MustCompile("^[0-9a-f]{32}$")
var legacyZIP = regexp.MustCompile(`^(bundle|inspect)-[0-9]+\.zip$`)

// Only sweep known host artifacts. Anonymous ZIPs can be abandoned before
// inspection. Legacy random tree names have no owner and are swept on boot.
func (m *Manager) cleanupStaging(owner string) error {
	root := filepath.Join(m.stateDir(), "staging")
	fi, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return &os.PathError{Op: "open staging directory", Path: root, Err: os.ErrInvalid}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	var failures []error
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		key := e.Name()
		if owner == "" && (e.IsDir() && stageID.MatchString(key) || e.Type().IsRegular() && legacyZIP.MatchString(key)) {
			if err := os.RemoveAll(filepath.Join(root, key)); err != nil {
				failures = append(failures, err)
			}
			continue
		}
		base, marker := strings.CutSuffix(key, ".lock")
		name, id, ok := strings.Cut(base, ".")
		if !ok || !stageID.MatchString(id) || seen[base] || (marker && !e.Type().IsRegular()) || (!marker && !e.IsDir()) {
			continue
		}
		if name != uploadOwner && (!nameRe.MatchString(name) || owner != "" && name != owner) {
			continue
		}
		seen[base] = true
		s, err := acquireStage(filepath.Join(root, base))
		if err != nil {
			failures = append(failures, fmt.Errorf("lock %s: %w", base, err))
			continue
		}
		if s != nil {
			if err := s.remove(); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(append(failures, syncDir(root))...)
}
