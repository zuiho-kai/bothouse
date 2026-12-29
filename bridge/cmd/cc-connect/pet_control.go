package main

// The plugin page's 「开启桌宠」(#3091): the management API starts and stops the desktop pet through
// the same detached `pet run` process as `bothouse pet start` (pet.go), tracks the first-start
// install minutes as a "starting" state, and forwards size changes to the running pet host's own
// POST /pet-size — the same route its right-click 大小 menu uses, so sizes persist the same way.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// petStartTimeout bounds one start watch: the first start installs the npm package and downloads
// Electron, which on a slow connection is minutes, not seconds.
const petStartTimeout = 15 * time.Minute

type petControl struct {
	paths      petPaths
	configPath string
	dataDir    string

	// opMu serializes start/stop themselves: without it two concurrent starts can both pass the
	// "already starting" check before either records runPID and spawn two pet relays.
	opMu      sync.Mutex
	mu        sync.Mutex
	starting  bool
	stopAsked bool
	runPID    int    // the `pet run` process this control launched, while it is still coming up
	startErr  string // last start failure, cleared by the next start
}

// wirePetControl backs the plugin page's pet switch. Wired next to wireFeatures in normal mode.
func wirePetControl(srv *core.ManagementServer, cfg *config.Config, configPath string) {
	c := &petControl{paths: petPathsFor(cfg.DataDir), configPath: configPath, dataDir: cfg.DataDir}
	srv.SetPetControlFuncs(c.status, c.control, c.setSize)
}

func (c *petControl) status() core.PetControlStatus {
	out := core.PetControlStatus{State: "stopped", Log: c.paths.logFile}
	if st, alive := readPetState(c.paths); alive {
		out.State = "running"
		out.Port = st.Port
		out.Since = st.Started
		out.Sizes = c.petSizes(st.Port)
		return out
	}
	c.mu.Lock()
	starting, err := c.starting, c.startErr
	c.mu.Unlock()
	if starting {
		out.State = "starting"
	} else {
		out.Error = err
	}
	return out
}

func (c *petControl) control(action string) error {
	if action == "stop" {
		return c.stop()
	}
	return c.start()
}

func (c *petControl) start() error {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	if c.starting {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	if _, alive := readPetState(c.paths); alive {
		return nil
	}
	cmd, err := spawnPet(c.paths, c.configPath)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.starting = true
	c.stopAsked = false
	c.startErr = ""
	c.runPID = cmd.Process.Pid
	c.mu.Unlock()
	go c.watch(cmd)
	return nil
}

// watch waits for the pet to come up, the `pet run` process to die, or the install to time out,
// then clears the starting state. The state file is the source of truth for "running": it appears
// only once the bundled pet is installed and its window process is up (pet.go petRun).
func (c *petControl) watch(cmd *exec.Cmd) {
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	deadline := time.Now().Add(petStartTimeout)
	for time.Now().Before(deadline) {
		if _, alive := readPetState(c.paths); alive {
			c.finish("")
			return
		}
		select {
		case <-exited:
			c.mu.Lock()
			asked := c.stopAsked
			c.mu.Unlock()
			if asked {
				c.finish("")
				return
			}
			c.finish(petStartFailure(c.paths.logFile))
			return
		case <-time.After(time.Second):
		}
	}
	c.finish("桌宠启动超时：首次安装要下载较多文件，请检查网络后再试。日志：" + c.paths.logFile)
}

func petStartFailure(logFile string) string {
	msg := "桌宠没能启动"
	if tail := petLogTail(logFile); tail != "" {
		msg += "：" + tail
	} else {
		msg += "，日志见 " + logFile
	}
	return msg
}

func (c *petControl) finish(err string) {
	c.mu.Lock()
	c.starting = false
	c.startErr = err
	c.runPID = 0
	c.mu.Unlock()
}

func (c *petControl) stop() error {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	pid := c.runPID
	c.stopAsked = true
	c.mu.Unlock()
	if pid != 0 {
		stopPetProcess(pid) // still installing: the pet never comes up, the watcher records no error
	}
	return stopPetRun(c.paths)
}

// ---- sizes: the running pet host owns them (its right-click 大小 menu writes the same route) ----

// petBoundRolesFile re-reads the plugin page's bindings the way the relay does (pet.go petBoundRoles).
func (c *petControl) petBoundRolesFile() map[string]string {
	raw, err := os.ReadFile(filepath.Join(c.dataDir, "plugins", "role-bindings.json"))
	if err != nil {
		return nil
	}
	var doc struct {
		Bindings map[string][]petBinding `json:"bindings"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	return petBoundRoles(doc.Bindings)
}

// petForRole is the pet instance a bound role drives: the relay's deterministic layout (pet_packs.go
// petPlan), so the page never sees the pet's internal instance ids.
func petForRole(bound map[string]string, role string) string {
	roles := make([]string, 0, len(bound))
	for r := range bound {
		roles = append(roles, r)
	}
	for _, a := range petPlan(roles) {
		if a.Role == role {
			return a.Pet
		}
	}
	return ""
}

// petMergedConfig is the pet host's merged config (GET /config: entry → config), down to the one
// field this control reads.
type petMergedConfig map[string]struct {
	Pets []struct {
		ID   string `json:"id"`
		Size int    `json:"size"`
	} `json:"pets"`
}

// petConfigSize finds one pet instance's size in the merged config; 0 when absent.
func petConfigSize(merged petMergedConfig, id string) int {
	for _, conf := range merged {
		for _, pet := range conf.Pets {
			if pet.ID == id {
				return pet.Size
			}
		}
	}
	return 0
}

func (c *petControl) petSizes(port int) map[string]int {
	bound := c.petBoundRolesFile()
	if len(bound) == 0 {
		return nil
	}
	var merged petMergedConfig
	if err := newDshPetClient(port).getJSON("/config", &merged); err != nil {
		return nil
	}
	out := map[string]int{}
	for role := range bound {
		if size := petConfigSize(merged, petForRole(bound, role)); size > 0 {
			out[role] = size
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (c *petControl) setSize(role string, size int) error {
	st, alive := readPetState(c.paths)
	if !alive {
		return fmt.Errorf("桌宠没在运行：先开启桌宠，再调显示大小")
	}
	bound := c.petBoundRolesFile()
	if _, ok := bound[role]; !ok {
		return fmt.Errorf("%s 没有开启桌宠：先在页面里给这个成员开", strings.TrimPrefix(role, "bridge:"))
	}
	pet := petForRole(bound, role)
	if pet == "" {
		return fmt.Errorf("找不到 %s 的桌宠", strings.TrimPrefix(role, "bridge:"))
	}
	return newDshPetClient(st.Port).postPetSize(pet, size)
}

// postPetSize is the pet host's own resize route (POST /pet-size, the right-click 大小 one).
// Business failures come back as HTTP 200 with {ok:false, message}, so the body decides.
func (c *dshPetClient) postPetSize(pet string, size int) error {
	body, _ := json.Marshal(map[string]any{"id": pet, "size": size})
	req, err := http.NewRequest("POST", c.base+"/pet-size", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	var reply struct {
		OK      *bool  `json:"ok"`
		Message string `json:"message"`
	}
	if err := c.sendJSON(req, &reply); err != nil {
		return err
	}
	if reply.OK != nil && !*reply.OK {
		if reply.Message != "" {
			return errors.New(reply.Message)
		}
		return fmt.Errorf("the pet refused the size change")
	}
	return nil
}

// getJSON is dshPetClient.do for reads: same token, answer decoded into out.
func (c *dshPetClient) getJSON(path string, out any) error {
	req, err := http.NewRequest("GET", c.base+path, nil)
	if err != nil {
		return err
	}
	return c.sendJSON(req, out)
}

func (c *dshPetClient) sendJSON(req *http.Request, out any) error {
	if c.liveToken != "" {
		req.Header.Set("X-DSH-Pet-Token", c.liveToken)
	} else if c.liveBase == "" {
		if t := dshPetToken(c.port); t != "" {
			req.Header.Set("X-DSH-Pet-Token", t)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %d %s", req.Method, req.URL.Path, resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	return json.Unmarshal(payload, out)
}

// petLogTail is the last bit of the pet's log for the page's error line.
func petLogTail(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return ""
	}
	const tail = 2048
	off := int64(0)
	if st.Size() > tail {
		off = st.Size() - tail
	}
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(buf)), "\n")
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
