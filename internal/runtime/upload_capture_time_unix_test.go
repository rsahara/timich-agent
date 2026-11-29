//go:build !windows

package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/rsahara/timich-agent/internal/config"
)

func TestUploadCompletesWithUnsupportedCaptureTime(t *testing.T) {
	for _, year := range []int{1890, 2300} {
		t.Run(strconv.Itoa(year), func(t *testing.T) {
			runUploadCompletionAndAbort(t, time.Date(year, 1, 2, 12, 0, 0, 0, time.UTC), true)
		})
	}
}

func setUploadTempCaptureTime(root config.UploadRootConfig, relativePath string, captureTime time.Time) error {
	file, _, _, err := openHashedUploadTempFile(root, relativePath)
	if err != nil {
		return err
	}
	defer file.Close()
	return stampUploadCaptureTime(file, captureTime)
}

func TestUploadCaptureTimeWithoutDirectoryListing(t *testing.T) {
	rootPath := t.TempDir()
	tempPath := filepath.Join(rootPath, "staging")
	if err := os.Mkdir(tempPath, 0o700); err != nil {
		t.Fatal(err)
	}
	finalFile := filepath.Join(tempPath, "upl_test.part")
	if err := os.WriteFile(finalFile, []byte("image"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{rootPath, tempPath} {
		if err := os.Chmod(dir, 0o300); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	}
	root := config.UploadRootConfig{Path: rootPath, TempPath: "staging"}
	captureTime := time.Date(2026, 4, 2, 5, 6, 7, 123456000, time.UTC)
	if err := setUploadTempCaptureTime(root, "staging/upl_test.part", captureTime); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(finalFile)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(captureTime) {
		t.Fatalf("mtime = %s, want %s", info.ModTime(), captureTime)
	}
}

func TestUploadCaptureTimeDoesNotWrapFarDates(t *testing.T) {
	root := config.UploadRootConfig{Path: t.TempDir(), TempPath: "staging"}
	if err := os.Mkdir(filepath.Join(root.Path, root.TempPath), 0o700); err != nil {
		t.Fatal(err)
	}
	relative := "staging/upl_test.part"
	tempPath := filepath.Join(root.Path, relative)
	if err := os.WriteFile(tempPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	probePath := filepath.Join(root.Path, "filesystem-date-probe")
	if err := os.WriteFile(probePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, year := range []int{1601, 2300, 2500} {
		captureTime := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
		stamp, err := unix.TimeToTimespec(captureTime)
		if err != nil {
			t.Fatal(err)
		}
		probeError := unix.UtimesNanoAt(unix.AT_FDCWD, probePath, []unix.Timespec{stamp, stamp}, 0)
		probe, err := os.Stat(probePath)
		if err != nil {
			t.Fatal(err)
		}
		representable := probeError == nil && probe.ModTime().Equal(captureTime)
		if err := setUploadTempCaptureTime(root, relative, captureTime); err != nil {
			if representable {
				t.Fatalf("filesystem supports %s but capture time was rejected: %v", captureTime, err)
			}
			continue
		}
		info, err := os.Stat(tempPath)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(captureTime) {
			t.Fatalf("mtime = %s, want %s", info.ModTime(), captureTime)
		}
	}
}

func TestUploadCaptureTimeRejectsSymlinkParent(t *testing.T) {
	root := config.UploadRootConfig{Path: t.TempDir(), TempPath: "staging/nested"}
	external := t.TempDir()
	if err := os.Mkdir(filepath.Join(external, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	tempPath := filepath.Join(external, "nested", "upl_test.part")
	if err := os.WriteFile(tempPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(tempPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(root.Path, "staging")); err != nil {
		t.Fatal(err)
	}
	err = setUploadTempCaptureTime(root, "staging/nested/upl_test.part", before.ModTime().Add(-time.Hour))
	if !errors.Is(err, ErrUploadPolicyInvalid) {
		t.Fatalf("set time through symlink: %v", err)
	}
	after, err := os.Stat(tempPath)
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("mtime changed outside upload root: %s -> %s", before.ModTime(), after.ModTime())
	}
}

func TestUploadCaptureTimeUsesVerifiedDescriptorAfterRename(t *testing.T) {
	root := config.UploadRootConfig{Path: t.TempDir(), TempPath: "staging"}
	original := filepath.Join(root.Path, "staging")
	if err := os.Mkdir(original, 0o700); err != nil {
		t.Fatal(err)
	}
	relative := "staging/upl_test.part"
	fullPath := filepath.Join(root.Path, relative)
	if err := os.WriteFile(fullPath, []byte("verified"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, size, checksum, err := openHashedUploadTempFile(root, relative)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if size != 8 || checksum != sha1Hex([]byte("verified")) {
		t.Fatalf("unexpected checksum or size")
	}
	if err := os.Rename(original, filepath.Join(root.Path, "renamed")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	unrelated := filepath.Join(outside, "upl_test.part")
	if err := os.WriteFile(unrelated, []byte("verified"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, original); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(unrelated)
	if err != nil {
		t.Fatal(err)
	}
	capturedAt := time.Date(2026, 4, 2, 5, 6, 7, 0, time.UTC)
	if err := stampUploadCaptureTime(file, capturedAt); err != nil {
		t.Fatal(err)
	}
	verified, err := file.Stat()
	if err != nil || !verified.ModTime().Equal(capturedAt) {
		t.Fatalf("verified descriptor mtime incorrect: %v, %v", verified, err)
	}
	after, err := os.Stat(unrelated)
	if err != nil || !info.ModTime().Equal(after.ModTime()) {
		t.Fatalf("unrelated file changed: %v, %v", after, err)
	}
}
