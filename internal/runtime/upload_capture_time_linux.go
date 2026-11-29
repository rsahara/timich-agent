package runtime

import (
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

const uploadSearchDirectory = unix.O_PATH

func stampUploadCaptureTime(file *os.File, capturedAt time.Time) error {
	timestamp, err := unix.TimeToTimespec(capturedAt)
	if err != nil {
		return uploadTimestampError(err)
	}
	// Address the open file through procfs as futimes does on Linux, but
	// pass seconds and nanoseconds separately and preserve the access time.
	fdPath := "/proc/self/fd/" + strconv.FormatUint(uint64(file.Fd()), 10)
	times := []unix.Timespec{{Nsec: unix.UTIME_OMIT}, timestamp}
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, fdPath, times, 0); err != nil {
		return uploadTimestampError(err)
	}
	return verifyUploadCaptureTime(file, capturedAt)
}
