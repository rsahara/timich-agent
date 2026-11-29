//go:build darwin

package runtime

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Darwin O_SEARCH is O_EXEC | O_DIRECTORY, with O_EXEC not exported by x/sys.
const uploadSearchDirectory = 0x40000000

func stampUploadCaptureTime(file *os.File, capturedAt time.Time) error {
	var stat unix.Stat_t
	fd := int(file.Fd())
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	// Futimes works on the open file without requiring directory listing
	// access. Build the timeval from seconds to avoid UnixNano overflow.
	access := unix.NsecToTimeval(int64(stat.Atim.Nsec / 1000 * 1000))
	access.Sec = stat.Atim.Sec
	capture := unix.NsecToTimeval(int64(capturedAt.Nanosecond() / 1000 * 1000))
	capture.Sec = capturedAt.Unix()
	if err := unix.Futimes(fd, []unix.Timeval{access, capture}); err != nil {
		return uploadTimestampError(err)
	}
	return verifyUploadCaptureTime(file, capturedAt)
}
