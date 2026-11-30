package core

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// setMirrorsFirst fixes the probe's answer for one test.
func setMirrorsFirst(t *testing.T, v bool) {
	t.Helper()
	mirrorsFirstOnce = sync.Once{}
	old := githubSlow
	githubSlow = func() bool { return v }
	t.Cleanup(func() { githubSlow = old; mirrorsFirstOnce = sync.Once{} })
}

func fakeUVWheel(t *testing.T, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, data := range map[string]string{
		"uv/__init__.py": "",
		"uv-" + uvVersion + ".data/scripts/" + uvExe(): body,
		"uv-" + uvVersion + ".data/scripts/uvx":        "uvx",
	} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(data))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func uvWheelName() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		return "uv-" + uvVersion + "-py3-none-macosx_11_0_arm64.whl"
	case "darwin/amd64":
		return "uv-" + uvVersion + "-py3-none-macosx_10_12_x86_64.whl"
	case "linux/amd64":
		return "uv-" + uvVersion + "-py3-none-manylinux_2_17_x86_64.manylinux2014_x86_64.whl"
	case "linux/arm64":
		return "uv-" + uvVersion + "-py3-none-manylinux_2_17_aarch64.manylinux2014_aarch64.whl"
	case "windows/amd64":
		return "uv-" + uvVersion + "-py3-none-win_amd64.whl"
	}
	return ""
}

func TestUVWheelForPicksThisMachine(t *testing.T) {
	v := uvVersion
	cases := []struct {
		name, goos, goarch string
		want               bool
	}{
		{"uv-" + v + "-py3-none-macosx_11_0_arm64.whl", "darwin", "arm64", true},
		{"uv-" + v + "-py3-none-macosx_10_12_x86_64.whl", "darwin", "arm64", false},
		{"uv-" + v + "-py3-none-macosx_10_12_x86_64.whl", "darwin", "amd64", true},
		{"uv-" + v + "-py3-none-manylinux_2_17_x86_64.manylinux2014_x86_64.whl", "linux", "amd64", true},
		{"uv-" + v + "-py3-none-musllinux_1_1_x86_64.whl", "linux", "amd64", false},
		{"uv-" + v + "-py3-none-manylinux_2_17_aarch64.manylinux2014_aarch64.whl", "linux", "arm64", true},
		{"uv-" + v + "-py3-none-win_amd64.whl", "windows", "amd64", true},
		{"uv-" + v + ".tar.gz", "darwin", "arm64", false},
		{"uv-0.0.1-py3-none-macosx_11_0_arm64.whl", "darwin", "arm64", false},
	}
	for _, c := range cases {
		if got := uvWheelFor(c.name, c.goos, c.goarch); got != c.want {
			t.Errorf("uvWheelFor(%s, %s/%s) = %v, want %v", c.name, c.goos, c.goarch, got, c.want)
		}
	}
}

// GitHub is slow here: uv comes from the first PyPI mirror's wheel (the binary inside, checked against the
// index's sha256) and GitHub is not asked at all.
func TestDownloadUVFromMirrorWhenGitHubSlow(t *testing.T) {
	name := uvWheelName()
	if name == "" {
		t.Skip("no wheel name for this test machine")
	}
	setMirrorsFirst(t, true)
	whl := fakeUVWheel(t, "THE-UV")
	sum := sha256.Sum256(whl)
	index := uvPyPIMirrors[0]
	page := `<html><body><a href="../../packages/ab/cd/uv-0.0.1-py3-none-any.whl#sha256=00">uv-0.0.1-py3-none-any.whl</a>` +
		`<a href="../../packages/0c/49/` + name + `#sha256=` + hex.EncodeToString(sum[:]) + `" data-requires-python="&gt;=3.8">` + name + `</a></body></html>`
	old := fetchUV
	t.Cleanup(func() { fetchUV = old })
	var got []string
	fetchUV = func(url string) ([]byte, error) {
		got = append(got, url)
		switch {
		case url == index:
			return []byte(page), nil
		case strings.HasSuffix(url, "/packages/0c/49/"+name):
			return whl, nil
		}
		return nil, errors.New("unexpected " + url)
	}
	dst := filepath.Join(t.TempDir(), "uv", uvExe())
	if err := downloadUV(dst); err != nil {
		t.Fatalf("downloadUV: %v (fetched %v)", err, got)
	}
	if b, _ := os.ReadFile(dst); string(b) != "THE-UV" {
		t.Fatalf("uv = %q, want the wheel's binary", b)
	}
	for _, u := range got {
		if strings.Contains(u, "github.com") {
			t.Fatalf("asked GitHub although it is slow here: %v", got)
		}
	}
	if want := strings.TrimSuffix(index, "simple/uv/") + "packages/0c/49/" + name; got[1] != want {
		t.Fatalf("wheel url %s, want %s", got[1], want)
	}
}

// A wheel that does not match the index's sha256 is not used; the next source is.
func TestDownloadUVMirrorChecksumMismatchFallsBackToGitHub(t *testing.T) {
	name := uvWheelName()
	if name == "" || runtime.GOOS == "windows" {
		t.Skip("fake archive is a tar.gz")
	}
	setMirrorsFirst(t, true)
	asset := uvAsset(runtime.GOOS, runtime.GOARCH)
	data, sum := fakeUVArchive(t, asset)
	page := `<a href="../../packages/x/` + name + `#sha256=` + strings.Repeat("0", 64) + `">` + name + `</a>`
	old := fetchUV
	t.Cleanup(func() { fetchUV = old })
	fetchUV = func(url string) ([]byte, error) {
		switch {
		case strings.HasSuffix(url, "/simple/uv/"):
			return []byte(page), nil
		case strings.HasSuffix(url, name):
			return fakeUVWheel(t, "TAMPERED"), nil
		case strings.HasSuffix(url, ".sha256"):
			return sum, nil
		case strings.Contains(url, "github.com"):
			return data, nil
		}
		return nil, errors.New("unexpected " + url)
	}
	dst := filepath.Join(t.TempDir(), "uv", uvExe())
	if err := downloadUV(dst); err != nil {
		t.Fatalf("downloadUV: %v", err)
	}
	if b, _ := os.ReadFile(dst); strings.Contains(string(b), "TAMPERED") {
		t.Fatal("used a wheel whose sha256 does not match the index")
	}
}

// Python: npmmirror first when GitHub is slow, GitHub after it; a mirror the user set is the only source.
func TestPythonInstallSources(t *testing.T) {
	t.Setenv("UV_PYTHON_INSTALL_MIRROR", "")
	t.Setenv("UV_PYTHON_DOWNLOADS_JSON_URL", "")
	setMirrorsFirst(t, true)
	s := pythonInstallSources()
	if len(s) != 2 || len(s[0]) != 1 || !strings.Contains(s[0][0], "npmmirror") || s[1] != nil {
		t.Fatalf("slow GitHub: %v", s)
	}
	setMirrorsFirst(t, false)
	s = pythonInstallSources()
	if len(s) != 2 || s[0] != nil || !strings.Contains(s[1][0], "npmmirror") {
		t.Fatalf("fast GitHub: %v", s)
	}
	t.Setenv("UV_PYTHON_INSTALL_MIRROR", "https://example.invalid/pbs")
	if s = pythonInstallSources(); len(s) != 1 || s[0] != nil {
		t.Fatalf("user mirror: %v", s)
	}
}

// The first install of uv's Python fails from GitHub: the mirror is tried next and its Python is used.
func TestUVPythonFallsBackToMirror(t *testing.T) {
	t.Setenv("UV_PYTHON_INSTALL_MIRROR", "")
	t.Setenv("UV_PYTHON_DOWNLOADS_JSON_URL", "")
	setMirrorsFirst(t, false)
	dataDir, _ := stubPythonEnv(t)
	own := filepath.Join(dataDir, "tools", "uv", uvExe())
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	py := filepath.Join(dataDir, "tools", "python", "cpython-3.12", "bin", "python3.12")
	installs := []string{}
	installed := false
	uvRun = func(_ time.Duration, _, _ string, env []string, args ...string) (string, error) {
		e := strings.Join(env, " ")
		switch {
		case args[1] == "install":
			if !strings.Contains(e, "UV_PYTHON_INSTALL_MIRROR=") {
				installs = append(installs, "github")
				return "stalled", errors.New("exit 1")
			}
			installs = append(installs, "mirror")
			installed = true
			_ = os.MkdirAll(filepath.Dir(py), 0o755)
			_ = os.WriteFile(py, []byte("#!/bin/sh\n"), 0o755)
			return "", nil
		case args[1] == "find" && installed && strings.Contains(e, "UV_PYTHON_INSTALL_DIR="):
			return py + "\n", nil
		}
		return "", errors.New("no python found")
	}
	gatePythonOK.Store(py, true)
	t.Cleanup(func() { gatePythonOK.Delete(py) })
	got, err := uvPython(dataDir)
	if err != nil || got != py {
		t.Fatalf("uvPython = %q, %v", got, err)
	}
	if strings.Join(installs, ",") != "github,mirror" {
		t.Fatalf("installs %v, want github then mirror", installs)
	}
}

// The setup wizard's tools step never waits for a uv download (#2195): with no uv here the persona names the
// path bothouse keeps its own at, and nothing is fetched.
func TestAgentToolsNoDownloadNamesOwnUV(t *testing.T) {
	if uvAsset(runtime.GOOS, runtime.GOARCH) == "" {
		t.Skip("no uv build for this machine")
	}
	withToolFS(t)
	fetchUV = func(url string) ([]byte, error) { t.Errorf("downloaded %s", url); return nil, os.ErrNotExist }
	t.Setenv("PATH", t.TempDir())
	data, wd := t.TempDir(), t.TempDir()
	res, err := EnableAgentTools(AgentToolOptions{DataDir: data, WorkDir: wd, AgentType: "claudecode", Lang: "zh", NoDownload: true})
	if err != nil {
		t.Fatal(err)
	}
	own := ownUV(data)
	if res.UV != own || strings.Contains(strings.Join(res.Warnings, " "), "uv not found") {
		t.Fatalf("uv %q warnings %v, want %q and no uv warning", res.UV, res.Warnings, own)
	}
	b, _ := os.ReadFile(res.PersonaFile)
	if !strings.Contains(string(b), own) {
		t.Fatalf("persona does not name %s:\n%s", own, b)
	}
}

// The first source is still crawling after the limit: the second starts and its answer is used.
func TestHedgedSecondWinsWhenFirstCrawls(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	b, err := hedged(func() ([]byte, error) { <-release; return []byte("slow"), nil },
		func() ([]byte, error) { return []byte("fast"), nil }, 10*time.Millisecond)
	if err != nil || string(b) != "fast" {
		t.Fatalf("got %q %v", b, err)
	}
	b, err = hedged(func() ([]byte, error) { return nil, errors.New("a") },
		func() ([]byte, error) { return nil, errors.New("b") }, time.Hour)
	if err == nil || !strings.Contains(err.Error(), "a") || !strings.Contains(err.Error(), "b") || b != nil {
		t.Fatalf("both fail: %q %v", b, err)
	}
}
