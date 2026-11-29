package runtime

import (
	"errors"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func openWindowsUploadStagingDirectory(rootPath, relativeDir string) (*os.Root, error) {
	dir, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	for _, segment := range strings.Split(relativeDir, "/") {
		info, err := dir.Lstat(segment)
		if err != nil {
			dir.Close()
			return nil, err
		}
		if !info.IsDir() {
			dir.Close()
			return nil, ErrUploadPolicyInvalid
		}
		next, err := dir.OpenRoot(segment)
		dir.Close()
		if err != nil {
			return nil, err
		}
		opened, err := next.Stat(".")
		if err != nil {
			next.Close()
			return nil, err
		}
		if !os.SameFile(info, opened) {
			next.Close()
			return nil, ErrUploadPolicyInvalid
		}
		dir = next
	}
	return dir, nil
}

func openUploadStagingFile(rootPath, relativePath string) (*os.File, error) {
	dir, err := openWindowsUploadStagingDirectory(rootPath, path.Dir(relativePath))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	name := path.Base(relativePath)
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrUploadPolicyInvalid
	}
	file, err := dir.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !os.SameFile(info, opened) {
		file.Close()
		return nil, ErrUploadPolicyInvalid
	}
	return file, nil
}

func createUploadTimestampProbe(rootPath, relativeDir, name string) (*os.File, func() error, error) {
	dir, err := openWindowsUploadStagingDirectory(rootPath, relativeDir)
	if err != nil {
		return nil, nil, err
	}
	probe, err := dir.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		dir.Close()
		return nil, nil, err
	}
	cleanup := func() error {
		closeErr := probe.Close()
		removeErr := dir.Remove(name)
		return errors.Join(closeErr, removeErr, dir.Close())
	}
	return probe, cleanup, nil
}

func stampUploadCaptureTime(file *os.File, capturedAt time.Time) error {
	// SetFileTime uses 100 ns ticks since 1601-01-01 UTC.
	epoch := time.Date(1601, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	seconds := capturedAt.Unix() - epoch
	if seconds < 0 || capturedAt.Year() > 9999 {
		return errUploadCaptureTimeUnsupported
	}
	ticks := uint64(seconds)*10000000 + uint64(capturedAt.Nanosecond()/100)
	timestamp := windows.Filetime{HighDateTime: uint32(ticks >> 32), LowDateTime: uint32(ticks)}
	if err := windows.SetFileTime(windows.Handle(file.Fd()), nil, nil, &timestamp); err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return errUploadCaptureTimeUnsupported
		}
		return err
	}
	return verifyUploadCaptureTime(file, capturedAt)
}
