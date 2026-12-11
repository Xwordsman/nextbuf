package plugins

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func (store *Store) saveArchive(bundle *Bundle) error {
	if err := os.MkdirAll(store.dir, 0750); err != nil {
		return err
	}
	root, err := os.OpenRoot(store.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Join(bundle.manifest.ID, bundle.manifest.Version, bundle.hash)
	name := filepath.Join(dir, "package.zip")
	info, err := root.Lstat(name)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() != int64(len(bundle.archive)) {
			return errors.New("stored plugin archive does not match its recorded contents")
		}
		return checkArchive(root, name, bundle.archive)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := root.MkdirAll(dir, 0750); err != nil {
		return err
	}
	staged := filepath.Join(dir, ".upload-"+rand.Text())
	file, err := root.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0640)
	if err != nil {
		return err
	}
	defer root.Remove(staged)
	_, writeErr := file.Write(bundle.archive)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return root.Rename(staged, name)
}

func checkArchive(root *os.Root, name string, expected []byte) error {
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	actual, err := io.ReadAll(io.LimitReader(file, int64(len(expected))+1))
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return errors.New("stored plugin archive does not match its recorded contents")
	}
	return nil
}
