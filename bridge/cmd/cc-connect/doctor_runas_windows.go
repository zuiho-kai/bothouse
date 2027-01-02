//go:build windows

package main

import (
	"fmt"
	"os"
)

func runDoctorUserIsolation(args []string) {
	fmt.Fprintln(os.Stderr, "doctor user-isolation: run_as_user is not supported on Windows")
	os.Exit(1)
}
