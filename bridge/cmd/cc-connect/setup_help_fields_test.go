package main

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestSetupHelpCoversWizardRequest(t *testing.T) {
	requestHelp, _, _ := strings.Cut(setupApplyFields, "\nOutput JSON:")
	request := reflect.TypeOf(core.WizardRequest{})
	var missing []string
	for i := range request.NumField() {
		field := request.Field(i)
		tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || tag == "" || tag == "-" {
			continue
		}

		// Match top-level rows, including dotted fields (discord.guild_id) and arrays (roles[]).
		row := regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(tag) + `(?:[ .]|\[\]|$).*`).FindString(requestHelp)
		if row == "" {
			missing = append(missing, tag)
			continue
		}
		if tag == "platform" && !strings.Contains(row, `"qq"`) {
			t.Errorf(`setup apply -h platform row is missing "qq"`)
		}
	}
	if len(missing) > 0 {
		t.Errorf("setup apply -h is missing request JSON fields: %s", strings.Join(missing, ", "))
	}
}

func TestSetupHelpExplainsApplyConstraints(t *testing.T) {
	for _, want := range []string{
		"every roles[] entry must create a new project",
		"Team settings such as gate still apply",
		"Omit gate when adding roles to keep the saved participation mode",
		"Written only to the roles in this request, and only for teams of 2+ roles",
		"the lead role's own project has it on",
		"fallback_role and\n                     fallback_bot_id are ignored",
		"requires exactly one role",
		"dry-run checks URL format only",
		"NapCat WebSocket connection test",
	} {
		if !strings.Contains(setupApplyFields, want) {
			t.Errorf("setup apply -h is missing %q", want)
		}
	}
}
