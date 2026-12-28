package livestream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// InstalledModels reads only the installed Ollama catalog on the bridge host.
func InstalledModels(ctx context.Context, port int) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/tags", port), nil)
	if err != nil {
		return nil, fmt.Errorf("build catalog request: %w", err)
	}
	res, err := publicHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read local catalog: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("local catalog returned HTTP %d", res.StatusCode)
	}
	var catalog struct {
		Models []struct {
			Name        string `json:"name"`
			RemoteHost  string `json:"remote_host"`
			RemoteModel string `json:"remote_model"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&catalog); err != nil || catalog.Models == nil {
		return nil, errors.New("invalid local catalog")
	}
	names := []string{}
	for _, model := range catalog.Models {
		name := strings.TrimSpace(model.Name)
		if model.RemoteHost == "" && model.RemoteModel == "" && core.ValidPublicModelName(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// TestPublicModel exercises the normal stateless request and reply validation.
// The sample has no room, viewer, topic, tools or playback destination.
func TestPublicModel(ctx context.Context, name string, port int) (string, error) {
	return (LocalModel{Name: name, Port: port}).Test(ctx)
}

func (model LocalModel) Test(ctx context.Context) (string, error) {
	reply, err := model.answer(ctx, Entry{Message: Message{Text: "Greet the audience in one short sentence."}}, "", PublicReply{})
	return reply.Text, err
}
