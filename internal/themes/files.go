package themes

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

type Files struct {
	dir, devDir string
	mu          sync.Mutex
	active      *Bundle
}

func NewFiles(dir, devDir string) *Files {
	return &Files{dir: dir, devDir: devDir}
}

func (files *Files) HasDevelopment() bool { return files.devDir != "" }

type BundleRef struct {
	ID, Version, BundleHash string
}

func (theme BundleRef) Valid() bool {
	return ValidID(theme.ID) && theme.ID != DefaultID && ValidVersion(theme.Version) && ValidHash(theme.BundleHash)
}

func (files *Files) Development() (*Bundle, error) {
	root, err := os.OpenRoot(files.devDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := readThemeFiles(root.FS(), false)
	if err != nil {
		return nil, err
	}
	return parseThemeBundle(entries)
}

func (theme BundleRef) storagePath() (string, error) {
	if !theme.Valid() {
		return "", errors.New("invalid theme bundle reference")
	}
	return filepath.Join(theme.ID, theme.Version, theme.BundleHash), nil
}

func (files *Files) Load(theme BundleRef) (*Bundle, error) {
	name, err := theme.storagePath()
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(files.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := readThemeFiles(dir.FS(), true)
	if err != nil {
		return nil, err
	}
	bundle, err := parseThemeBundle(entries)
	if err != nil {
		return nil, err
	}
	if bundle.hash != theme.BundleHash || bundle.manifest.ID != theme.ID || bundle.manifest.Version != theme.Version {
		return nil, errors.New("theme bundle does not match the installed version")
	}
	return bundle, nil
}

func (files *Files) ForPage(theme BundleRef, preview bool) (*Bundle, error) {
	if preview {
		return files.Load(theme)
	}
	files.mu.Lock()
	defer files.mu.Unlock()
	if files.active != nil && files.active.hash == theme.BundleHash {
		return files.active, nil
	}
	bundle, err := files.Load(theme)
	if err != nil {
		return nil, err
	}
	files.active = bundle
	return bundle, nil
}

func (files *Files) Install(theme BundleRef, bundle *Bundle) error {
	name, err := theme.storagePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(files.dir, 0750); err != nil {
		return err
	}
	root, err := os.OpenRoot(files.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Lstat(name); err == nil {
		_, err := files.Load(theme)
		return err
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(name), 0750); err != nil {
		return err
	}
	stagePath, err := os.MkdirTemp(files.dir, ".install-")
	if err != nil {
		return err
	}
	stage := filepath.Base(stagePath)
	defer root.RemoveAll(stage)
	for file, data := range bundle.files {
		destination := filepath.Join(stage, filepath.FromSlash(file))
		if err := root.MkdirAll(filepath.Dir(destination), 0750); err != nil {
			return err
		}
		if err := root.WriteFile(destination, data, 0640); err != nil {
			return err
		}
	}
	return root.Rename(stage, name)
}

func (files *Files) Remove(theme BundleRef) error {
	name, err := theme.storagePath()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(files.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.RemoveAll(name); err != nil {
		return err
	}
	root.Remove(filepath.Dir(name))
	root.Remove(filepath.Dir(filepath.Dir(name)))
	files.mu.Lock()
	defer files.mu.Unlock()
	if files.active != nil && files.active.hash == theme.BundleHash {
		files.active = nil
	}
	return nil
}
