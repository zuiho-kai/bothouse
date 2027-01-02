package discord

import (
	"errors"
	"net/http"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

func TestWorkspaceErrMarksUnknownChannelAsGone(t *testing.T) {
	unknownChannel := &discordgo.RESTError{
		Response: &http.Response{StatusCode: http.StatusNotFound},
		Message:  &discordgo.APIErrorMessage{Code: discordgo.ErrCodeUnknownChannel, Message: "Unknown Channel"},
	}
	wrapped := workspaceErr(unknownChannel)
	if !errors.Is(wrapped, core.ErrTeamWorkspacePermanent) {
		t.Fatalf("workspaceErr(404/10003) = %v, want ErrTeamWorkspacePermanent", wrapped)
	}
	if !errors.Is(wrapped, core.ErrChannelGone) {
		t.Fatalf("workspaceErr(404/10003) = %v, want ErrChannelGone", wrapped)
	}

	forbidden := &discordgo.RESTError{
		Response: &http.Response{StatusCode: http.StatusForbidden},
		Message:  &discordgo.APIErrorMessage{Code: discordgo.ErrCodeMissingPermissions, Message: "Missing Permissions"},
	}
	wrappedForbidden := workspaceErr(forbidden)
	if !errors.Is(wrappedForbidden, core.ErrTeamWorkspacePermanent) {
		t.Fatalf("workspaceErr(403) = %v, want ErrTeamWorkspacePermanent", wrappedForbidden)
	}
	if errors.Is(wrappedForbidden, core.ErrChannelGone) {
		t.Fatalf("workspaceErr(403) must not wrap ErrChannelGone: %v", wrappedForbidden)
	}

	if got := wrapMissedMessagesErr(unknownChannel); !errors.Is(got, core.ErrChannelGone) {
		t.Fatalf("wrapMissedMessagesErr(404/10003) = %v, want ErrChannelGone", got)
	}
	if got := wrapMissedMessagesErr(forbidden); errors.Is(got, core.ErrChannelGone) {
		t.Fatalf("wrapMissedMessagesErr(403) must not wrap ErrChannelGone: %v", got)
	}
}

// Only Discord's Unknown Channel code proves the channel was deleted. A 404 without that code
// (no JSON body from a proxy, an unknown route) must not prune the channel's sessions.
func TestChannelGoneRequiresUnknownChannelCode(t *testing.T) {
	for name, err := range map[string]*discordgo.RESTError{
		"no body":         {Response: &http.Response{StatusCode: http.StatusNotFound}},
		"code 0":          {Response: &http.Response{StatusCode: http.StatusNotFound}, Message: &discordgo.APIErrorMessage{Message: "404: Not Found"}},
		"unknown message": {Response: &http.Response{StatusCode: http.StatusNotFound}, Message: &discordgo.APIErrorMessage{Code: discordgo.ErrCodeUnknownMessage}},
	} {
		if errors.Is(workspaceErr(err), core.ErrChannelGone) {
			t.Errorf("%s: workspaceErr wraps ErrChannelGone", name)
		}
		if errors.Is(wrapMissedMessagesErr(err), core.ErrChannelGone) {
			t.Errorf("%s: wrapMissedMessagesErr wraps ErrChannelGone", name)
		}
	}
}
