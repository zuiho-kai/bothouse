package core

import (
	"os"
	"syscall"
)

func nextProjectSingleLink(f *os.File, _ os.FileInfo) bool {
	var stat syscall.ByHandleFileInformation
	return syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &stat) == nil && stat.NumberOfLinks == 1
}
