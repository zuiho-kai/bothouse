package main

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestDeviceOwnerAndReadback(t *testing.T) {
	claims := core.CallerClaims{Platform: "chat", UserID: "owner", Project: "sim"}
	args := []string{"demo", "set_volume", "30"}
	for _, kind := range []string{core.CallerBot, core.CallerScheduled, core.CallerLocal, "guest", ""} {
		claims.Kind = kind
		if _, err := newDeviceRequest(args, claims); err == nil {
			t.Fatalf("accepted %q", kind)
		}
	}
	claims.Kind = core.CallerHuman
	command, err := newDeviceRequest(args, claims)
	if err != nil || command.Owner != "chat:owner" || command.Project != "sim" || command.ID == "" {
		t.Fatalf("bad device command: %+v %v", command, err)
	}
	previous, volume := 70, 30
	receipt := deviceReceipt{ID: command.ID, Action: command.Action, Role: command.Role, Code: "ok", OK: true, Online: true, Verified: true, Volume: &volume, Previous: &previous}
	if err := command.confirm(receipt); err != nil {
		t.Fatal(err)
	}
	volume = 70
	if command.confirm(receipt) == nil {
		t.Fatal("accepted a write without matching readback")
	}
	volume, receipt.ID = 30, "stale"
	if command.confirm(receipt) == nil {
		t.Fatal("accepted another request's receipt")
	}
}
