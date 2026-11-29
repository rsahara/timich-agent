//go:build !windows

package runtime

import (
	"errors"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

func openUploadStagingDirectory(rootPath, relativeDir string) (int, error) {
	dir, err := unix.Open(rootPath, uploadSearchDirectory|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, segment := range strings.Split(relativeDir, "/") {
		next, err := unix.Openat(dir, segment, uploadSearchDirectory|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(dir)
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			return -1, ErrUploadPolicyInvalid
		}
		if err != nil {
			return -1, err
		}
		dir = next
	}
	return dir, nil
}

func openUploadStagingFile(rootPath, relativePath string) (*os.File, error) {
	dir, err := openUploadStagingDirectory(rootPath, path.Dir(relativePath))
	if err != nil {
		return nil, err
	}
	fd, err := unix.Openat(dir, path.Base(relativePath), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	unix.Close(dir)
	if errors.Is(err, unix.ELOOP) {
		return nil, ErrUploadPolicyInvalid
	}
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), relativePath), nil
}

func createUploadTimestampProbe(rootPath, relativeDir, name string) (*os.File, func() error, error) {
	dir, err := openUploadStagingDirectory(rootPath, relativeDir)
	if err != nil {
		return nil, nil, err
	}
	fd, err := unix.Openat(dir, name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, 0o600)
	if err != nil {
		unix.Close(dir)
		return nil, nil, err
	}
	probe := os.NewFile(uintptr(fd), name)
	cleanup := func() error {
		// SMB can require the name to remain present while setting attributes.
		closeErr := probe.Close()
		removeErr := unix.Unlinkat(dir, name, 0)
		return errors.Join(closeErr, removeErr, unix.Close(dir))
	}
	return probe, cleanup, nil
}

func uploadTimestampError(err error) error {
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ERANGE) || errors.Is(err, unix.EOVERFLOW) {
		return errUploadCaptureTimeUnsupported
	}
	return err
}
