package core

// The first `setup apply` of a fresh install needs uv (the agent tools, the role wikis) and a Python ≥3.12
// (ProductPython), and on a machine with neither it downloads both from GitHub. On many mainland China
// networks GitHub's release files only trickle in: measured 2026-11-30 on a Mac with no proxy, 1.1 MB of
// uv's 19 MB release file in 40 s (~30 KB/s). The bytes never stop, so the download's idle timeout never
// fires, and the channel page's 120 s wait for apply ran out first: "成员没写进后台", two of three fresh
// runs in #2190 (#2195). The same files are on mirrors there (same run: tuna's uv index in 3 s, npmmirror's
// python-build-standalone listing in 1 s), so one probe per process says which side goes first and the
// other one is the fallback. Both are checked: uv's wheel against the sha256 the index lists, and uv
// itself checks the Python archives against the hashes built into it, wherever they came from.

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	// uvPyPIMirrors: PyPI mirrors with uv's wheels (the wheel carries the same standalone binary as the release).
	uvPyPIMirrors = []string{"https://pypi.tuna.tsinghua.edu.cn/simple/uv/", "https://mirrors.aliyun.com/pypi/simple/uv/"}
	// pythonMirrorCN: python-build-standalone's releases on npmmirror, in the layout UV_PYTHON_INSTALL_MIRROR takes.
	pythonMirrorCN = "https://registry.npmmirror.com/-/binary/python-build-standalone"
)

// The probe: the first 256 KB of uv's release file. 256 KB in 3 s is ~85 KB/s, at which uv alone (19 MB)
// takes about four minutes; below that the mirrors go first.
const githubProbeBytes = 256 << 10

var githubProbeLimit = 3 * time.Second

// GitHub can pass the probe and then crawl (2026-11-30: one fresh run had no uv after 2.5 minutes, the next
// had uv and Python in 40 s). So the first source gets a time limit before the other one starts: uv (19 MB)
// in 20 s, Python (~20 MB through uv) in 45 s; the two together stay well under the page's 120 s for apply.
var (
	uvHedgeAfter        = 20 * time.Second
	pythonFirstTryLimit = 45 * time.Second
)

// hedged runs first; when it has not answered after `after` (or fails), second runs too, and the first good
// answer wins. Both failing returns both errors. The loser is left to finish on its own (fetchUV has no cancel).
func hedged(first, second func() ([]byte, error), after time.Duration) ([]byte, error) {
	type res struct {
		b   []byte
		err error
	}
	ch := make(chan res, 2)
	run := func(f func() ([]byte, error)) { go func() { b, err := f(); ch <- res{b, err} }() }
	run(first)
	timer := time.NewTimer(after)
	defer timer.Stop()
	started, failed := 1, 0
	var errs []error
	for {
		select {
		case <-timer.C:
			if started == 1 {
				run(second)
				started = 2
			}
		case r := <-ch:
			if r.err == nil {
				return r.b, nil
			}
			errs = append(errs, r.err)
			failed++
			if started == 1 {
				run(second)
				started = 2
			} else if failed == 2 {
				return nil, errors.Join(errs...)
			}
		}
	}
}

// githubSlow is swappable in tests.
var githubSlow = probeGitHubSlow

var (
	mirrorsFirstOnce sync.Once
	mirrorsFirstVal  bool
)

// mirrorsFirst: whether downloads here try the mirrors before GitHub (probed once per process).
func mirrorsFirst() bool {
	mirrorsFirstOnce.Do(func() { mirrorsFirstVal = githubSlow() })
	return mirrorsFirstVal
}

func probeGitHubSlow() bool {
	asset := uvAsset(runtime.GOOS, runtime.GOARCH)
	if asset == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), githubProbeLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", uvDownloadBase+uvVersion+"/"+asset, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", githubProbeBytes-1))
	req.Header.Set("User-Agent", "bothouse-updater")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return true
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return true
	}
	n, _ := io.Copy(io.Discard, io.LimitReader(resp.Body, githubProbeBytes))
	return n < githubProbeBytes
}

// uvFromGitHub: uv's binary from its GitHub release, checked against the release's .sha256.
func uvFromGitHub(asset string) ([]byte, error) {
	u := uvDownloadBase + uvVersion + "/" + asset
	data, err := fetchUV(u)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", u, err)
	}
	sum, err := fetchUV(u + ".sha256")
	if err != nil {
		return nil, fmt.Errorf("%s.sha256: %w", u, err)
	}
	if err := VerifyReleaseChecksum(data, sum, asset); err != nil {
		return nil, err
	}
	return extractNamed(data, asset, uvExe())
}

// uvFromPyPIMirrors: uv's binary out of its wheel on the first PyPI mirror that has it.
func uvFromPyPIMirrors() ([]byte, error) {
	var errs []error
	for _, index := range uvPyPIMirrors {
		bin, err := uvFromPyPI(index, runtime.GOOS, runtime.GOARCH)
		if err == nil {
			return bin, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", index, err))
	}
	return nil, errors.Join(errs...)
}

var simpleIndexLink = regexp.MustCompile(`<a\s[^>]*href="([^"]+)"[^>]*>([^<]+)</a>`)

func uvFromPyPI(index, goos, goarch string) ([]byte, error) {
	page, err := fetchUV(index)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(index)
	if err != nil {
		return nil, err
	}
	for _, m := range simpleIndexLink.FindAllStringSubmatch(string(page), -1) {
		name := strings.TrimSpace(html.UnescapeString(m[2]))
		if !uvWheelFor(name, goos, goarch) {
			continue
		}
		href, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil {
			return nil, err
		}
		want := strings.TrimPrefix(href.Fragment, "sha256=")
		if want == "" || want == href.Fragment {
			return nil, fmt.Errorf("%s: the index lists no sha256", name)
		}
		href.Fragment = ""
		whl, err := fetchUV(base.ResolveReference(href).String())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		got := sha256.Sum256(whl)
		if !strings.EqualFold(hex.EncodeToString(got[:]), want) {
			return nil, fmt.Errorf("%s: sha256 mismatch", name)
		}
		return wheelScript(whl, uvExe())
	}
	return nil, fmt.Errorf("no uv %s wheel for %s/%s", uvVersion, goos, goarch)
}

// uvWheelFor: whether name is uv's pinned-version wheel for this machine.
func uvWheelFor(name, goos, goarch string) bool {
	if !strings.HasPrefix(name, "uv-"+uvVersion+"-") || !strings.HasSuffix(name, ".whl") {
		return false
	}
	switch goos {
	case "darwin":
		arch := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[goarch]
		return arch != "" && strings.Contains(name, "macosx") && strings.Contains(name, arch)
	case "linux":
		arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goarch]
		return arch != "" && strings.Contains(name, "manylinux") && strings.Contains(name, arch)
	case "windows":
		arch := map[string]string{"amd64": "win_amd64", "arm64": "win_arm64"}[goarch]
		return arch != "" && strings.Contains(name, arch)
	}
	return false
}

// wheelScript: the file <name>.data/scripts/<exe> of a wheel (where uv's wheel keeps the binary).
func wheelScript(whl []byte, exe string) ([]byte, error) {
	r, err := zip.NewReader(bytes.NewReader(whl), int64(len(whl)))
	if err != nil {
		return nil, err
	}
	for _, f := range r.File {
		if strings.HasSuffix(f.Name, ".data/scripts/"+exe) && !f.FileInfo().IsDir() {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(rc)
		}
	}
	return nil, fmt.Errorf("%s not in the wheel", exe)
}

// pythonInstallSources: the extra env for each `uv python install` try, in order: GitHub (uv's default) and
// npmmirror, mirrors first when the probe says so. A mirror the user set themselves is the only one.
func pythonInstallSources() [][]string {
	for _, kv := range []string{"UV_PYTHON_INSTALL_MIRROR", "UV_PYTHON_DOWNLOADS_JSON_URL"} {
		if os.Getenv(kv) != "" {
			return [][]string{nil}
		}
	}
	cn := []string{"UV_PYTHON_INSTALL_MIRROR=" + pythonMirrorCN}
	if mirrorsFirst() {
		return [][]string{cn, nil}
	}
	return [][]string{nil, cn}
}
