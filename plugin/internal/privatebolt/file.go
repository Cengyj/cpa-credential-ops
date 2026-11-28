// Package privatebolt guards private authority stores against accidental
// initialization of existing empty files. It does not repair missing evidence.
package privatebolt

import (
	"errors"
	"os"
)

// OpenFile is a bbolt OpenFile hook. bbolt initializes zero-length files before
// transactions can inspect them, so only a file we create may enter that path.
func OpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	if flags&os.O_CREATE == 0 || flags&os.O_TRUNC != 0 {
		return os.OpenFile(path, flags, mode)
	}
	file, err := os.OpenFile(path, flags|os.O_EXCL, mode)
	if !errors.Is(err, os.ErrExist) {
		return file, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("unsafe private database file")
	}
	file, err = os.OpenFile(path, flags&^os.O_CREATE, mode)
	if err != nil {
		return nil, err
	}
	info, err = file.Stat()
	if err == nil && info.Size() > 0 {
		return file, nil
	}
	if err == nil {
		err = errors.New("existing private database is empty")
	}
	return nil, errors.Join(err, file.Close())
}
