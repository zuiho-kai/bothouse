//go:build !windows

package main

import (
	"os/exec"
	"reflect"
	"testing"
)

func TestParseAndFormatRetiringPIDs(t *testing.T) {
	got := parseRetiringPIDs(" 300, 100 , 200,100,bad,0,-5 ")
	want := []int{300, 100, 200}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseRetiringPIDs() = %v, want %v", got, want)
	}

	if gotNil := parseRetiringPIDs(""); gotNil != nil {
		t.Fatalf("parseRetiringPIDs(\"\") = %v, want nil", gotNil)
	}

	m := map[int]bool{300: true, 100: true, 200: true, 999: false}
	if s := formatRetiringPIDs(m); s != "100,200,300" {
		t.Fatalf("formatRetiringPIDs() = %q, want %q", s, "100,200,300")
	}
}

func TestBuildKeeperExecEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", keeperRetiringEnv + "=11,22", "HOME=/tmp"}
	env := buildKeeperExecEnv(base, map[int]bool{44: true, 33: true})
	want := []string{"PATH=/usr/bin", "HOME=/tmp", keeperRetiringEnv + "=33,44"}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("buildKeeperExecEnv() = %v, want %v", env, want)
	}

	envEmpty := buildKeeperExecEnv(base, nil)
	wantEmpty := []string{"PATH=/usr/bin", "HOME=/tmp"}
	if !reflect.DeepEqual(envEmpty, wantEmpty) {
		t.Fatalf("buildKeeperExecEnv(nil) = %v, want %v", envEmpty, wantEmpty)
	}
}

func TestWaitInheritedWorkerReapsChild(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 7")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	pid := cmd.Process.Pid
	ch := make(chan workerExit, 1)
	go waitInheritedWorker(pid, ch)
	ev := <-ch
	if ev.pid != pid || ev.code != 7 {
		t.Fatalf("waitInheritedWorker() = %+v, want pid=%d code=7", ev, pid)
	}
}
