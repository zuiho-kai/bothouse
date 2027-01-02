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
