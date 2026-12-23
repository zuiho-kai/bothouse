package main

import (
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"
)

// Invoked only by an isolated launchd integration run, never by the normal suite.
func TestManagedTrayQuitHelper(t *testing.T) {
	trigger := os.Getenv("BOTHOUSE_TEST_TRAY_QUIT_TRIGGER")
	if trigger == "" {
		t.Skip("isolated launchd helper")
	}
	os.Args = []string{os.Args[0]}
	if startDesktopTray() {
		t.Fatal("isolated HOME started native tray")
	}
	fmt.Println("isolated HOME: native tray skipped")
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(trigger); err == nil {
			requestDesktopShutdown()
			<-desktopShutdown
			slog.Info("shutdown requested", "source", "tray")
			stopDesktopService()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("tray quit trigger timed out")
}

func TestDesktopTraySkipsLaunchdKeeper(t *testing.T) {
	originalArgs := os.Args
	t.Cleanup(func() { os.Args = originalArgs })
	os.Args = []string{"bothouse"}
	t.Setenv("BOTHOUSE_NO_TRAY", "")
	t.Setenv("BOTHOUSE_TRAY", "on")
	t.Setenv("BOTHOUSE_LAUNCHD_LABEL", "")
	t.Setenv("XPC_SERVICE_NAME", "com.bothouse.service")
	t.Setenv(workerEnv, "")

	if desktopTrayEnabled(os.Args[1:]) {
		t.Error("launchd keeper enabled a duplicate tray")
	}
	t.Setenv(workerEnv, "1")
	if !desktopTrayEnabled(os.Args[1:]) {
		t.Error("launchd worker lost its tray")
	}
	t.Setenv(workerEnv, "")
	t.Setenv("XPC_SERVICE_NAME", "")
	if !desktopTrayEnabled(os.Args[1:]) {
		t.Error("standalone launch lost its tray")
	}
}
