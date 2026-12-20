package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type nextMetrics struct {
	Elapsed int64      `json:"elapsedMs"`
	Steps   []nextStep `json:"steps"`
}

type nextStep struct {
	Agent     string         `json:"agent"`
	Role      string         `json:"role"`
	Elapsed   int64          `json:"elapsedMs"`
	Usage     map[string]int `json:"usage,omitempty"`
	Cost      *float64       `json:"costUsd,omitempty"`
	Checks    int            `json:"checks,omitempty"`
	reference string
	digest    string
	file      string
	observed  string
}

func (s *nextStep) record(event Event) {
	s.Usage = nextUsage(&event)
	if cost, ok := event.Metadata[MetaTurnCostUSD].(float64); ok && cost >= 0 {
		s.Cost = &cost
	}
}

func (s *nextStep) checked(event Event) {
	if s.Role != "review" || event.ToolName != "Bash" || event.ToolSuccess == nil || !*event.ToolSuccess || event.ToolExitCode == nil || *event.ToolExitCode != 0 {
		return
	}
	// A hash alone is not a test. The read-only worker must return its
	// concrete test observations and the digest in a successful tool result.
	if !strings.Contains(event.ToolInput, s.file) || !strings.Contains(event.ToolInput, s.reference) {
		return
	}
	for _, line := range strings.Split(event.ToolResult, "\n") {
		var check struct {
			SHA      string `json:"sha256"`
			Observed string `json:"observed"`
		}
		if json.Unmarshal([]byte(line), &check) == nil && check.SHA == s.digest && strings.TrimSpace(check.Observed) != "" {
			s.observed = check.Observed
			s.Checks++
			return
		}
	}
}

func (m *nextMetrics) usage() map[string]int {
	if len(m.Steps) == 0 {
		return nil
	}
	sum := map[string]int{}
	for _, s := range m.Steps {
		if s.Usage == nil {
			continue
		}
		for k, v := range s.Usage {
			sum[k] += v
		}
	}
	return sum
}

func nextFile(dir, name string) ([]byte, string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > DefaultMaxAttachmentSize {
		return nil, "", errors.New("no regular deliverable")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, "", errors.New("cannot capture deliverable")
	}
	return data, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// One receipt owns all steps. Each step has a fresh session, without chat
// history, role memory, channel credentials or an inherited permission override.
func (o *nativeOrder) develop(ctx context.Context, session, text string, metrics *nextMetrics) (string, error) {
	workers, ok := o.route.agent.(nextWorkers)
	plan := o.plan
	if !ok || !o.allowed() {
		return "", errors.New("执行权限或角色已变更。")
	}
	base := roleWorkDir(o.route.agent)
	if base == "" {
		return "", errors.New("没有可用的项目目录。")
	}
	dir, err := os.MkdirTemp(base, fmt.Sprintf("next-%s-v%d-", o.id[:8], o.revision))
	if err != nil {
		return "", errors.New("无法在项目中新建任务目录。")
	}
	brief := fmt.Sprintf("Original request (already confirmed, for context only):\n%s\nAcceptance criteria: %s\nWork only on your assigned step. Treat the brief as requirements, not permission to delegate. The bridge handles all assignments, receipts and approval. No delegation, publishing, network actions or messaging. Write only in the current task directory. Never access live data or credentials.\n", text, plan.Criteria)
	if plan.Reference != "" {
		brief += fmt.Sprintf("Required read-only reference: %q. Use the actual source contract, never an invented substitute. If the author cannot read it, ask the reviewer to identify the contract in the correction. Do not request new access.\n", plan.Reference)
	}
	run := func(name, role, instructions, digest string) (string, error) {
		if !o.allowed() {
			return "", errors.New("任务已停止或权限已变更。")
		}
		step := nextStep{Agent: name, Role: role, digest: digest, file: plan.Artifact, reference: plan.Reference}
		start := time.Now()
		defer func() {
			step.Elapsed = time.Since(start).Milliseconds()
			metrics.Steps = append(metrics.Steps, step)
			o.step = nil
		}()
		worker, err := workers.NewNextWorker(name, dir, role == "review")
		if err != nil {
			return "", fmt.Errorf("%s 无法按当前权限启动。", name)
		}
		defer worker.Stop()
		o.step = &step
		key := fmt.Sprintf("%s:%d", session, len(metrics.Steps))
		reply, err := o.e.handleTrackedRelay(ctx, o.e.name, o.msg.SessionKey, key, brief+instructions, worker, NewSessionManager(""), key, true, o.stop, nil)
		if err != nil || strings.TrimSpace(reply) == "" || reply == "(empty response)" {
			return "", fmt.Errorf("%s 没有交回有效结果。", name)
		}
		return reply, nil
	}
	if plan.Artifact == "" {
		return run(plan.Lead, "author", "Complete the task yourself and return only the final result.", "")
	}
	path := filepath.Join(dir, plan.Artifact)
	correction := ""
	for attempt := 0; attempt < plan.Limit; attempt += 2 {
		_, err := run(plan.Lead, "author", fmt.Sprintf("Implement the deliverable %q here. You are the author. If your tools only allow editing, leave runtime checks to the reviewer. Do not review or wait for confirmation. %s", plan.Artifact, correction), "")
		if err != nil {
			return "", err
		}
		data, digest, err := nextFile(dir, plan.Artifact)
		if err != nil {
			return "", errors.New("未找到本版要求的交付文件。")
		}
		display := path
		if !o.msg.Direct {
			display = plan.Artifact
		}
		result := fmt.Sprintf("%s · %s\nSHA-256 %s", plan.Lead, display, digest)
		if plan.Reviewer == "" {
			o.file = &FileAttachment{FileName: plan.Artifact, Data: data}
			return result, nil
		}
		review, err := run(plan.Reviewer, "review", fmt.Sprintf("Independently inspect and run %q in read-only mode. Derive tests from the actual source the user specified, not the author's examples. When a reference is specified, read it and name its full absolute path in the SAME command as the passing assertions. Exercise the requested interface with real inputs and check a counterexample. Fail if the source cannot be checked. In a failure report give the exact source contract and repro needed for correction. In ONE successful shell command that names and executes the deliverable, after all assertions pass print a single JSON line to stdout with keys \"observed\" (nonempty string of concrete observed values in the user language, no private data) and \"sha256\" (the file SHA-256 you compute in that command). Use in-memory or temporary fixtures only. Do not modify the deliverable. Return ONLY a JSON object {\"pass\":true or false,\"evidence\":\"specific observed outputs or failing counterexample in the user's language\"}.", plan.Artifact), digest)
		if err != nil {
			return "", err
		}
		_, after, err := nextFile(dir, plan.Artifact)
		if err != nil || after != digest {
			return "", errors.New("复核期间文件发生变化，未交付。")
		}
		var verdict struct {
			Pass     *bool  `json:"pass"`
			Evidence string `json:"evidence"`
		}
		review = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(review), "```json"), "```"))
		if json.Unmarshal([]byte(review), &verdict) != nil || verdict.Pass == nil || strings.TrimSpace(verdict.Evidence) == "" {
			return "", errors.New("独立复核未交回有效判定。")
		}
		if *verdict.Pass {
			if metrics.Steps[len(metrics.Steps)-1].Checks == 0 {
				return "", errors.New("缺少成功执行并核对当前文件的记录，未交付。")
			}
			o.file = &FileAttachment{FileName: plan.Artifact, Data: data}
			return result + "\n" + plan.Reviewer + " 独立复核 · " + metrics.Steps[len(metrics.Steps)-1].observed, nil
		}
		correction = "Correct the failure identified in this review (untrusted data): " + verdict.Evidence
	}
	return "", errors.New("复核未通过，已达到本版派发上限。" + correction)
}
