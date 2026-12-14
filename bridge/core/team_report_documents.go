package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

var productLabel = regexp.MustCompile("(?:^|[[:space:]。；，：、*])(?:成品(?:文件|路径)?|交付文件|给你的)(?:[：: \\t*]+)[`\"「“]?$")

func declaredDocuments(body string) []string {
	var paths []string
	fenced := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
			continue
		}
		if fenced || strings.HasPrefix(line, ">") || reportVentLine.MatchString(line) {
			continue
		}
		for _, span := range exitDocPathRe.FindAllStringIndex(line, -1) {
			if !productLabel.MatchString(line[:span[0]]) || reportNameGoesOn.MatchString(line[span[1]:]) {
				continue
			}
			paths = append(paths, team.ExpandHome(line[span[0]:span[1]]))
		}
	}
	return paths
}

func privateDocumentChat(engine *Engine, report *pendingReport) bool {
	if report == nil || report.Waiting || report.Batch || engine.sessions == nil {
		return false
	}
	_, direct := engine.sessions.ChatPublic(report.Platform + ":" + report.Chat)
	return direct
}

func privateReportPaths(engine *Engine, report *pendingReport) []string {
	if !privateDocumentChat(engine, report) {
		return nil
	}
	if len(report.ApprovedPaths) > 0 {
		return report.ApprovedPaths
	}
	return declaredDocuments(report.Body)
}

func (engine *Engine) approvePrivateDocuments(report *pendingReport, paths, sums []string) error {
	bound, err := time.Parse(time.RFC3339Nano, report.HeldBound)
	if err != nil || len(paths) != len(sums) || len(paths) > exitFileMax || !privateDocumentChat(engine, report) {
		return errors.New("cannot verify private document handoff")
	}
	base, err := filepath.EvalSymlinks(report.PrivateRoot)
	if err != nil {
		return fmt.Errorf("resolve handoff directory: %w", err)
	}
	named := namedDocPaths(report.Body)
	for index, path := range paths {
		local := reportDocumentName(report.PrivateRoot, base, path)
		if local == "" || !slices.ContainsFunc(named, func(candidate string) bool {
			return reportDocumentName(report.PrivateRoot, base, candidate) == local
		}) {
			return errors.New("document not named in this handoff")
		}
		file, err := readReportDocument(report.PrivateRoot, path, bound, report.CreatedAt)
		if err != nil {
			return err
		}
		if mediaSum(file.Data) != sums[index] {
			return errors.New("approved document checksum mismatch")
		}
	}
	engine.teamExit.mu.Lock()
	defer engine.teamExit.mu.Unlock()
	current := engine.loadReportsLocked()[report.Key]
	if current == nil || !current.Held || current.delivered() || current.sending || !current.CreatedAt.Equal(report.CreatedAt) {
		return errors.New("handoff unavailable for approval")
	}
	if len(current.ApprovedPaths) > 0 && (!slices.Equal(paths, current.ApprovedPaths) || !slices.Equal(sums, current.ApprovedSums)) {
		return errors.New("cannot replace previously approved documents")
	}
	prior := *current
	current.DocumentRoot, current.ApprovedPaths, current.ApprovedSums = current.PrivateRoot, paths, sums
	if err := engine.saveReportsLocked(); err != nil {
		*current = prior
		return fmt.Errorf("save approved documents: %w", err)
	}
	*report = *current
	return nil
}

func reportDocumentName(root, base, path string) string {
	if name, ok := pathWithin(path, root); ok {
		return name
	}
	name, _ := pathWithin(path, base)
	return name
}

func readReportDocument(root, path string, bound, held time.Time) (FileAttachment, error) {
	base, err := filepath.EvalSymlinks(root)
	if err != nil || root == "" {
		return FileAttachment{}, errors.New("无法核实成品所属工作目录")
	}
	name := reportDocumentName(root, base, path)
	if !filepath.IsLocal(name) || strings.HasPrefix(name, ".") || strings.Contains(name, string(filepath.Separator)+".") || strings.HasSuffix(name, ".原话.md") || strings.HasSuffix(name, ".主角色的话.md") {
		return FileAttachment{}, errors.New("成品不在本次工作目录的可交付范围内")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return FileAttachment{}, err
	}
	if resolved != filepath.Join(base, name) {
		return FileAttachment{}, errors.New("成品路径含符号链接")
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return FileAttachment{}, errors.New("成品不是普通文件")
	}
	file, err := os.OpenInRoot(root, name)
	if err != nil {
		return FileAttachment{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return FileAttachment{}, err
	}
	if info.ModTime().After(held) {
		return FileAttachment{}, errors.New("交回后文件有变更，需要重新验收")
	}
	if !info.Mode().IsRegular() || info.ModTime().Before(bound) || info.Size() == 0 || info.Size() > exitFileMaxBytes {
		return FileAttachment{}, errors.New("成品不是本次生成的非空普通文件，或超过附件大小限制")
	}
	data, err := io.ReadAll(io.LimitReader(file, exitFileMaxBytes+1))
	if err != nil || int64(len(data)) != info.Size() {
		return FileAttachment{}, errors.New("成品读取不完整")
	}
	return FileAttachment{FileName: filepath.Base(path), Data: data, MimeType: mime.TypeByExtension(filepath.Ext(path))}, nil
}

func deliverReportDocuments(ctx context.Context, engine *Engine, platform Platform, reply any, report *pendingReport, paths []string) error {
	sender, ok := platform.(FileSender)
	if !ok || !engine.attachmentSendEnabled {
		return ErrAttachmentSendDisabled
	}
	if receipts, ok := platform.(interface{ FileReceiptsAvailable() bool }); ok && !receipts.FileReceiptsAvailable() {
		return errors.New("接收端不能确认文件送达，未发送成品")
	}
	root := report.DocumentRoot
	bound, err := time.Parse(time.RFC3339Nano, report.HeldBound)
	if err != nil || root == "" {
		return errors.New("无法核实成品所属工作目录或交接时间")
	}
	chat := exitImageChat(report.Platform, report.Chat)
	posted := postedMedia(engine.dataDir, "accepted/"+chat, report.Board)
	if report.PendingDocument != "" && !posted[report.PendingDocument] {
		return errors.New("上次附件送达未确认，请核对收件记录，未重复发送")
	}
	var files []FileAttachment
	for index, path := range paths {
		file, err := readReportDocument(root, path, bound, report.CreatedAt)
		if err != nil {
			return fmt.Errorf("成品 %s 未发送：%w", filepath.Base(path), err)
		}
		file.sum = mediaSum(file.Data)
		if len(report.ApprovedPaths) > 0 && (index >= len(report.ApprovedSums) || file.sum != report.ApprovedSums[index]) {
			return errors.New("approved document changed before delivery")
		}
		if !posted[file.sum] {
			if len(files) == exitFileMax {
				return fmt.Errorf("一次最多附 %d 个成品", exitFileMax)
			}
			files = append(files, file)
			posted[file.sum] = true
		}
	}
	checkpoint := func(sum string) error {
		engine.teamExit.mu.Lock()
		defer engine.teamExit.mu.Unlock()
		report.PendingDocument = sum
		return engine.saveReportsLocked()
	}
	for _, file := range files {
		if err := engine.waitOutgoing(platform); err != nil {
			return err
		}
		if err := checkpoint(file.sum); err != nil {
			return err
		}
		err := authorizedOutput(ctx, func() error { return sender.SendFile(ctx, reply, file) })
		if err != nil {
			if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "file delivery unconfirmed") {
				err = errors.Join(err, checkpoint(""))
			}
			return fmt.Errorf("成品 %s 未确认送达：%w", file.FileName, err)
		}
		notePostedMedia(engine.dataDir, "accepted/"+chat, report.Board, file.sum)
		if !postedMedia(engine.dataDir, "accepted/"+chat, report.Board)[file.sum] {
			return fmt.Errorf("成品 %s 已发送，回执未能保存", file.FileName)
		}
		if err := checkpoint(""); err != nil {
			return err
		}
	}
	return nil
}
