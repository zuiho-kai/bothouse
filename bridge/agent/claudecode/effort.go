package claudecode

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
)

// transcriptChunkSize bounds each backwards read of the JSONL transcript. A
// turn's request is followed by its tool results and final answer, so the
// newest api-request is near the end; reading 1MiB chunks usually finds it on
// the first read. Measured on 12-12: maomao's live transcript was 333KB and
// zzzx-test's 1.3MB.
const transcriptChunkSize = 1 << 20

// GetEffectiveReasoningEffort reports the effort Claude Code actually sent on
// the last API request. The CLI's --effort flag is optional; when the user
// did not configure one the CLI falls back to its own default (medium today),
// and the transcript is the only place that records the value that was sent.
func (cs *claudeSession) GetEffectiveReasoningEffort() string {
	path := cs.transcriptPath()
	if path == "" {
		return ""
	}
	return transcriptReasoningEffort(path)
}

// transcriptReasoningEffort scans a Claude Code JSONL transcript backwards for
// params.output_config.effort on the newest api-request line. It returns ""
// when the file is unreadable or the request carried no effort, so the footer
// omits the segment instead of inventing a tier.
func transcriptReasoningEffort(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return ""
	}

	var partial []byte // unterminated line carried from the newer chunk
	for end := st.Size(); end > 0; {
		start := end - transcriptChunkSize
		if start < 0 {
			start = 0
		}
		buf := make([]byte, end-start)
		if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
			return ""
		}
		data := append(buf, partial...)
		if start > 0 {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				// The whole chunk is one partial line; carry it to the
				// previous chunk and keep looking.
				partial = data
				end = start
				continue
			}
			partial = append(partial[:0], data[:i]...)
			data = data[i+1:]
		}
		if effort := effortInLines(data); effort != "" {
			return effort
		}
		end = start
	}
	return ""
}

// effortInLines returns the effort from the newest api-request line in data.
func effortInLines(data []byte) string {
	lines := bytes.Split(data, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if !bytes.Contains(line, []byte(`"api-request"`)) || !bytes.Contains(line, []byte(`"output_config"`)) {
			continue
		}
		var probe struct {
			Type   string `json:"type"`
			Params struct {
				OutputConfig struct {
					Effort string `json:"effort"`
				} `json:"output_config"`
			} `json:"params"`
		}
		if json.Unmarshal(line, &probe) != nil || probe.Type != "api-request" {
			continue
		}
		return probe.Params.OutputConfig.Effort
	}
	return ""
}
