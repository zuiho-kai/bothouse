package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #2989: computer use is off until `bothouse computer install`. No shebang stand-ins here: the
// fake driver bytes are never executed, so these run on Windows too (as in #3368).

func stubCuaInstall(t *testing.T, bin []byte, archiveSHA string) (downloads *int) {
	t.Helper()
	prevDownload, prevVerify, prevSpec, prevStart := cuaDownloadFn, cuaVerifyVendorFn, cuaSpecFor, cuaStartHostFn
	prevEnv, hadEnv := os.LookupEnv(cuaDriverPathEnv)
	_ = os.Unsetenv(cuaDriverPathEnv)
	t.Cleanup(func() {
		cuaDownloadFn, cuaVerifyVendorFn, cuaSpecFor, cuaStartHostFn = prevDownload, prevVerify, prevSpec, prevStart
		if hadEnv {
			_ = os.Setenv(cuaDriverPathEnv, prevEnv)
		}
		SetGlobalCuaDriverHost(nil)
		SetComputerUseEnabled(false)
	})
	archive := buildTestTarGz(t, cuaDriverBinaryName, bin)
	if archiveSHA == "" {
		archiveSHA = shaHex(archive)
	}
	spec := cuaDriverSpec{
		version:       "0.0.0-test",
		binaryName:    cuaDriverBinaryName,
		archiveName:   "test.tar.gz",
		archiveURL:    "https://example.invalid/test.tar.gz",
		archiveSHA256: archiveSHA,
		binarySHA256:  shaHex(bin),
	}
	cuaSpecFor = func(string, string) (cuaDriverSpec, bool) { return spec, true }
	n := 0
	cuaDownloadFn = func(string) ([]byte, error) { n++; return archive, nil }
	cuaVerifyVendorFn = func(string) error { return nil }
	return &n
}

func computerToolNames(cli string) []string {
	var out []string
	for _, tl := range TapToolsFor(cli, true) {
		if strings.HasPrefix(tl.Name, "bothouse_computer_") {
			out = append(out, tl.Name)
		}
	}
	return out
}

func TestComputerUse_NotInstalledDoesNothing(t *testing.T) {
	dir := t.TempDir()
	downloads := stubCuaInstall(t, []byte("fake-cua-driver"), "")
	started := 0
	cuaStartHostFn = func(string) *CuaDriverHost { started++; return &CuaDriverHost{} }

	if _, ok := CuaDriverInstalled(dir); ok {
		t.Fatal("empty data dir must not count as installed")
	}
	h := StartCuaDriverHostIfInstalled(dir)
	SetGlobalCuaDriverHost(h)
	if h != nil || started != 0 || *downloads != 0 {
		t.Fatalf("not installed: host=%v started=%d downloads=%d, want nil/0/0", h, started, *downloads)
	}
	if names := computerToolNames("claudecode"); len(names) != 0 {
		t.Fatalf("computer tools listed before install: %v", names)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("data dir touched before install: %v", entries)
	}
}

func TestComputerUse_InstallThenStartListsTools(t *testing.T) {
	dir := t.TempDir()
	bin := []byte("fake-cua-driver")
	downloads := stubCuaInstall(t, bin, "")
	started := 0
	cuaStartHostFn = func(string) *CuaDriverHost { started++; return &CuaDriverHost{} }

	info, err := InstallCuaDriver(dir)
	if err != nil {
		// develop's EnsureCuaDriver is macOS-only until the Windows driver (#3369) lands
		if !strings.Contains(err.Error(), "not supported") {
			t.Fatalf("InstallCuaDriver: %v", err)
		}
		t.Skipf("no cua-driver for this OS yet: %v", err)
	}
	if *downloads != 1 || info.Version != "0.0.0-test" || info.SHA256 != shaHex(bin) {
		t.Fatalf("install info=%+v downloads=%d", info, *downloads)
	}
	if !strings.HasPrefix(info.Path, filepath.Clean(dir)) {
		t.Fatalf("installed outside the data dir: %s", info.Path)
	}
	if _, ok := CuaDriverInstalled(dir); !ok {
		t.Fatal("installed driver not seen as installed")
	}
	// next bridge start: host starts, tools appear
	h := StartCuaDriverHostIfInstalled(dir)
	SetGlobalCuaDriverHost(h)
	if h == nil || started != 1 {
		t.Fatalf("installed: host=%v started=%d, want started once", h, started)
	}
	if names := computerToolNames("claudecode"); len(names) == 0 {
		t.Fatal("computer tools missing after install and start")
	}
	if names := computerToolNames("codex"); len(names) != 0 {
		t.Fatalf("codex keeps its native computer use: %v", names)
	}
	// a damaged binary counts as not installed again
	if err := os.WriteFile(info.Path, []byte("tampered"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := CuaDriverInstalled(dir); ok {
		t.Fatal("tampered binary must not count as installed")
	}
}

func TestComputerUse_InstallChecksumMismatchWritesNothing(t *testing.T) {
	dir := t.TempDir()
	stubCuaInstall(t, []byte("fake-cua-driver"), strings.Repeat("0", 64))
	_, err := InstallCuaDriver(dir)
	if err == nil {
		t.Fatal("install with a wrong checksum must fail")
	}
	if !errors.Is(err, ErrUpdateChecksum) && !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("err = %v, want ErrUpdateChecksum", err)
	}
	p, _, _ := cuaDriverInstalledBin(dir)
	if fileExists(p) {
		t.Fatalf("checksum mismatch left a binary at %s", p)
	}
	if _, ok := CuaDriverInstalled(dir); ok {
		t.Fatal("checksum mismatch must leave computer use off")
	}
}

func TestComputerUse_MCPChildFlag(t *testing.T) {
	stubCuaInstall(t, []byte("x"), "")
	if len(computerToolNames("claudecode")) != 0 {
		t.Fatal("tools listed with no host and no flag")
	}
	SetComputerUseEnabled(true)
	if len(computerToolNames("claudecode")) == 0 {
		t.Fatal("mcp-tap child mounted with --computer must list the tools")
	}
}
