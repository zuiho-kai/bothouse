//go:build !darwin && !freebsd && !openbsd && !netbsd && !linux

package core

import "os"

func fillPlatformFileStamp(_ *boardFileStamp, _ os.FileInfo) {}
