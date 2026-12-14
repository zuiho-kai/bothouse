package core

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const teamTaskMetricsFile = "team_task_metrics.jsonl"

type teamTaskMetrics struct {
	Interruptions *int      `json:"interruptions"`
	Reworks       *int      `json:"reworks"`
	RequestedAt   time.Time `json:"requested_at,omitzero"`
	UsableAt      time.Time `json:"usable_at,omitzero"`
	TimeToUsable  *int64    `json:"time_to_usable_ms"`
}

type taskMetricEvent struct {
	ID   int       `json:"id"`
	Kind string    `json:"kind"`
	Key  string    `json:"key,omitempty"`
	At   time.Time `json:"at"`
}

func recordTeamTaskInterruption(dataDir string, board int, key string, at time.Time) {
	recordTaskMetric(dataDir, board, "interruption", key, at)
}

func recordTeamTaskRework(dataDir string, board int, key string, at time.Time) {
	recordTaskMetric(dataDir, board, "rework", key, at)
}

func recordTaskMetric(dataDir string, board int, kind, key string, at time.Time) {
	if dataDir == "" || board <= 0 || at.IsZero() || key == "" {
		return
	}
	event := taskMetricEvent{ID: board, Kind: kind, Key: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), At: at}
	line, err := json.Marshal(event)
	if err == nil {
		var file *os.File
		file, err = os.OpenFile(filepath.Join(dataDir, teamTaskMetricsFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			defer file.Close()
			_, err = file.Write(append(line, '\n'))
		}
	}
	if err != nil {
		slog.Warn("team task: cannot append metric", "board", board, "kind", kind, "error", err)
	}
}

func scanTaskMetricLines(path string, visit func([]byte)) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		slog.Warn("team task: cannot read metric source", "error", err)
		return
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		visit(scanner.Bytes())
	}
	if err := scanner.Err(); err != nil {
		slog.Warn("team task: incomplete metric source", "error", err)
	}
}

func taskRequestDigest(text string) string {
	if index := strings.LastIndex(text, latestMark); index >= 0 {
		text = text[index+len(latestMark):]
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(text))))
}

func recordTeamTaskRequest(dataDir, teamDir string, board int, before time.Time) {
	var item teamTaskBoardItem
	for _, row := range readTeamTaskBoard(teamDir) {
		if row.ID == board {
			item = row
			break
		}
	}
	if item.Chat == "" || item.Dispatcher == "" {
		return
	}
	words := handoffUserWords(item.Where)
	if words == "" {
		return
	}
	quote, _, _ := strings.Cut(words, "\n")
	quote = strings.TrimSpace(strings.TrimPrefix(quote, ">"))
	if quote == "" {
		return
	}
	var matched time.Time
	quoteDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(quote)))
	ambiguous := false
	path := EventStreamPath(dataDir)
	for _, source := range []string{path + ".1", path} {
		scanTaskMetricLines(source, func(line []byte) {
			if !bytes.Contains(line, []byte(`"message"`)) {
				return
			}
			var event StreamEvent
			if json.Unmarshal(line, &event) != nil || event.Type != StreamEventMessage || event.Source != "bridge" ||
				event.Project != item.Dispatcher || chatOf(event.SessionKey) != chatOf(item.Chat) || event.Time.IsZero() || event.Time.After(before) ||
				event.Data["human"] != true || event.Data["trigger"] != TurnTriggerUser || event.Data["queued"] == true {
				return
			}
			digest := event.RequestDigest
			if digest == "" {
				digest = taskRequestDigest(event.Text)
			}
			if digest == quoteDigest {
				ambiguous = ambiguous || (!matched.IsZero() && !matched.Equal(event.Time))
				matched = event.Time
			}
		})
	}
	if !ambiguous && !matched.IsZero() {
		recordTaskMetric(dataDir, board, "request", "message", matched)
	}
}

func readTeamTaskMetrics(engines []*Engine) map[int]*teamTaskMetrics {
	metrics := map[int]*teamTaskMetrics{}
	lead := inboxLead(engines)
	if lead == nil || lead.dataDir == "" {
		return metrics
	}
	get := func(id int) *teamTaskMetrics {
		if metrics[id] == nil {
			metrics[id] = &teamTaskMetrics{}
		}
		return metrics[id]
	}
	for _, engine := range engines {
		if engine.dataDir != lead.dataDir {
			continue
		}
		engine.teamExit.mu.Lock()
		for _, report := range engine.loadReportsLocked() {
			if !reportInboxResult(report) || report.Batch || report.Board <= 0 || strings.TrimSpace(report.Body) == "" ||
				strings.HasPrefix(report.Verdict, "撤销：") || strings.HasPrefix(report.Verdict, sameTaskVerdict("pass", "")) {
				continue
			}
			metric := get(report.Board)
			if metric.UsableAt.IsZero() || report.DeliveredAt.Before(metric.UsableAt) {
				metric.UsableAt = report.DeliveredAt
			}
		}
		engine.teamExit.mu.Unlock()
	}
	boardRejects := map[int]int{}
	scanTaskMetricLines(filepath.Join(lead.team.dir, "board-events.jsonl"), func(line []byte) {
		var event struct {
			ID   json.Number `json:"id"`
			Kind string      `json:"kind"`
			At   time.Time   `json:"ts"`
		}
		if json.Unmarshal(line, &event) != nil || (event.Kind != "rejected" && event.Kind != "question_sent") || event.At.IsZero() {
			return
		}
		if id, err := strconv.Atoi(event.ID.String()); err == nil && id > 0 {
			if event.Kind == "question_sent" {
				metric := get(id)
				if metric.Interruptions == nil {
					metric.Interruptions = new(int)
				}
				*metric.Interruptions++
				return
			}
			boardRejects[id]++
			get(id)
		}
	})
	type metricIdentity struct {
		id        int
		kind, key string
	}
	seen := map[metricIdentity]bool{}
	reopens := map[int]int{}
	scanTaskMetricLines(filepath.Join(lead.dataDir, teamTaskMetricsFile), func(line []byte) {
		var event taskMetricEvent
		if json.Unmarshal(line, &event) != nil || event.ID <= 0 || event.At.IsZero() || event.Key == "" {
			return
		}
		identity := metricIdentity{event.ID, event.Kind, event.Key}
		if seen[identity] {
			return
		}
		seen[identity] = true
		metric := get(event.ID)
		switch event.Kind {
		case "start":
			if metric.Interruptions == nil {
				metric.Interruptions = new(int)
			}
			if metric.Reworks == nil {
				metric.Reworks = new(int)
			}
		case "request":
			metric.RequestedAt = event.At
		case "interruption":
			if metric.Interruptions == nil {
				metric.Interruptions = new(int)
			}
			*metric.Interruptions++
		case "rework":
			if metric.Reworks == nil {
				metric.Reworks = new(int)
			}
			*metric.Reworks++
		case "reopen":
			reopens[event.ID]++
		}
	})
	for id, metric := range metrics {
		if boardRejects[id]+reopens[id] > 0 {
			if metric.Reworks == nil {
				metric.Reworks = new(int)
			}
			*metric.Reworks = max(*metric.Reworks, boardRejects[id]) + reopens[id]
		}
		if !metric.RequestedAt.IsZero() && !metric.UsableAt.Before(metric.RequestedAt) {
			elapsed := metric.UsableAt.Sub(metric.RequestedAt).Milliseconds()
			metric.TimeToUsable = &elapsed
		}
	}
	return metrics
}
