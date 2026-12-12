package core

// Setup wizard, 自建平台 (cloud_web). cc-connect only plugs into the platform: each role dials
// the platform's CWIP endpoint as one bot (platform/cloud-web, protocol in docs/cloud-web.md).
// The platform here is the role-household hub (role-household/rh/hub.py + rh/cloudweb.py).
//
//   wizard ─▶ LocalHubStatus  managed hub (<data_dir>/hub/hub.json) or anything on 127.0.0.1:8790
//          ─▶ StartLocalHub   embedded hub source + uv  →  detached python -m rh.hub
//          ─▶ TestCloudWeb    WebSocket handshake with the bot token (101 / 401 / no answer)
//          ─▶ ApplyWizard     [[projects.platforms]] type = "cloud_web", ws_url ?bot=<project>
//
// A request platform name maps to a preset (cloudWebPresets). Another CWIP platform (DSH 网页)
// is one more entry there — same options, its own allow_from.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// WizardCloudWeb is the platform the roles join. Both fields may be left empty when this
// wizard started the local hub: url defaults to it and its bot token is filled in server-side.
type WizardCloudWeb struct {
	URL   string `json:"url,omitempty"`   // http(s)://host[:port] of the platform (or its ws(s)://…/cloud-web/ws)
	Token string `json:"token,omitempty"` // the platform's bot token
}

// cloudWebPreset is what differs between CWIP platforms; the rest of the options are the same.
type cloudWebPreset struct {
	AllowFrom string // user_id of the person the bots take orders from
}

// cloudWebPresets: request platform name → preset. All write [[projects.platforms]] type = "cloud_web".
// 来源：rh/cloudweb.py 文件头与 rh/hub.py：hub 里人类成员的 user_id 是 "user"（线上 ~/.cc-connect/config.toml
// 的 cloud_web 段也是 allow_from = "user"）。DSH 网页以后加一条 {AllowFrom: "owner"}（任务说明 2026-10-21）。
var cloudWebPresets = map[string]cloudWebPreset{
	"cloud_web": {AllowFrom: "user"},
}

func isCloudWebPlatform(p string) bool {
	_, ok := cloudWebPresets[p]
	return ok
}

// 来源：platform/cloud-web/protocol.go defaultWSPath。
const cloudWebWSPath = "/cloud-web/ws"

// 来源：role-household rh/hub.py main() --port 默认 8790（--host 默认 127.0.0.1）。变量便于测试替换。
var localHubPort = 8790

// cloudWebWSBase turns what the user typed into the ws(s)://host/path the bots dial, without a
// query. Same mapping as platform/cloud-web resolveWSURL: http → ws, https → wss, a bare host →
// ws; an http(s) address gets /cloud-web/ws appended to its path.
func cloudWebWSBase(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("empty address")
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("not an address: %q", raw)
	}
	// localhost = this machine: written as 127.0.0.1, which the local hub listens on (localhost may
	// resolve to ::1 first) and which the local hub's address is compared with (resolveCloudWeb)
	if strings.EqualFold(u.Hostname(), "localhost") {
		if p := u.Port(); p != "" {
			u.Host = "127.0.0.1:" + p
		} else {
			u.Host = "127.0.0.1"
		}
	}
	path := strings.TrimRight(u.Path, "/")
	switch u.Scheme {
	case "http", "https":
		if u.Scheme == "http" {
			u.Scheme = "ws"
		} else {
			u.Scheme = "wss"
		}
		if !strings.HasSuffix(path, cloudWebWSPath) {
			path += cloudWebWSPath
		}
	case "ws", "wss":
		if path == "" {
			path = cloudWebWSPath
		}
	default:
		return "", fmt.Errorf("address must start with http://, https://, ws:// or wss://: %q", raw)
	}
	u.Path, u.RawPath, u.RawQuery, u.Fragment, u.User = path, "", "", "", nil
	return u.String(), nil
}

// cloudWebPageURL is the platform's web page for a ws base: wss://h/p/cloud-web/ws → https://h/p/.
func cloudWebPageURL(wsBase string) string {
	u, err := url.Parse(wsBase)
	if err != nil {
		return ""
	}
	if u.Scheme == "wss" {
		u.Scheme = "https"
	} else {
		u.Scheme = "http"
	}
	u.Path = strings.TrimSuffix(u.Path, cloudWebWSPath) + "/"
	u.RawQuery = ""
	return u.String()
}

// cloudWebBotURL is the ws_url of one role: ?bot=<project>&name=<display name>[&mention_id=<Discord bot ID>]
// [&avatar=<default-library slug or picture URL>] (rh/cloudweb.py 文件头「连接」). mention_id lets
// teammates' <@id> written for Discord @ it on the hub too.
func cloudWebBotURL(wsBase, project, name, mentionID, avatar string) string {
	// written by hand rather than url.Values.Encode (which sorts keys): bot first, like the hand-made configs
	q := "bot=" + url.QueryEscape(project)
	if name != "" && name != project {
		q += "&name=" + url.QueryEscape(name)
	}
	if mentionID != "" {
		q += "&mention_id=" + url.QueryEscape(mentionID)
	}
	if avatar != "" {
		q += "&avatar=" + url.QueryEscape(avatar)
	}
	return wsBase + "?" + q
}

// cloudWebAvatar: the hub's avatar param for a library picture — the slug when it is a picture of
// the default pack (the hub ships those five), else its URL on this management page.
func cloudWebAvatar(dataDir, host, slug string) string {
	if slug == "" {
		return ""
	}
	_, pack, ok := LibraryAvatarImage(dataDir, slug)
	if (ok && pack == LibraryDefaultPack) || (!ok && IsAvatar(slug)) {
		return slug
	}
	if !ok || host == "" {
		return ""
	}
	return "http://" + host + "/api/v1/library/avatar-image/" + url.PathEscape(slug)
}

// sameCloudWebHub: two addresses lead to the same platform (scheme, host and path; query ignored).
func sameCloudWebHub(a, b string) bool {
	x, err1 := cloudWebWSBase(stripQuery(a))
	y, err2 := cloudWebWSBase(stripQuery(b))
	return err1 == nil && err2 == nil && x == y
}

// sameLocalHub: a and b are the same hub path on this machine, whatever the port. A DSH channel host
// (dsh web) listens on a new random port each start, so its roles' ws_url keep the old one (#1662).
func sameLocalHub(a, b string) bool {
	x, err1 := url.Parse(stripQuery(strings.TrimSpace(a)))
	y, err2 := url.Parse(stripQuery(strings.TrimSpace(b)))
	if err1 != nil || err2 != nil || x.Path != y.Path {
		return false
	}
	loop := func(h string) bool { return h == "127.0.0.1" || h == "localhost" || h == "::1" }
	return loop(x.Hostname()) && loop(y.Hostname())
}

func stripQuery(s string) string {
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		return s[:i]
	}
	return s
}

// cloudWebQuery reads one query value of a ws_url ("" when absent or unparsable).
func cloudWebQuery(wsURL, key string) string {
	u, err := url.Parse(strings.TrimSpace(wsURL))
	if err != nil {
		return ""
	}
	return u.Query().Get(key)
}

// ── test connection ───────────────────────────────────────────

// CloudWebTestResult: code is ok | unauthorized | unreachable | not_found | redirect | bad_url | error.
type CloudWebTestResult struct {
	OK      bool   `json:"ok"`
	Code    string `json:"code"`
	Status  int    `json:"status,omitempty"` // HTTP status of the handshake
	Message string `json:"message,omitempty"`
	Fix     string `json:"fix,omitempty"`
	PageURL string `json:"page_url,omitempty"` // the platform's web page (no token in it)
}

// 来源：实现者定。本机或局域网的握手通常几十毫秒；跨公网（线上 wss://<vps>）实测 1 秒内。5 秒还没回就当连不上。
var cloudWebTestTimeout = 5 * time.Second

// TestCloudWeb opens the WebSocket handshake a bot would (Authorization: Bearer <token>) and closes
// it right after the 101, before registering, so nothing shows up on the platform.
func TestCloudWeb(ctx context.Context, rawURL, token, lang string) CloudWebTestResult {
	base, err := cloudWebWSBase(stripQuery(rawURL))
	if err != nil {
		return cloudWebTestText(lang, CloudWebTestResult{Code: "bad_url"}, err.Error())
	}
	res := CloudWebTestResult{PageURL: cloudWebPageURL(base)}
	status, location, err := cloudWebHandshake(ctx, base, token)
	res.Status = status
	switch {
	case err != nil:
		res.Code = "unreachable"
		return cloudWebTestText(lang, res, err.Error())
	case status == http.StatusSwitchingProtocols:
		res.OK, res.Code = true, "ok"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		res.Code = "unauthorized"
	case status == http.StatusNotFound:
		res.Code = "not_found"
	case status >= 300 && status < 400:
		res.Code = "redirect"
		return cloudWebTestText(lang, res, location)
	default:
		res.Code = "error"
	}
	return cloudWebTestText(lang, res, "HTTP "+strconv.Itoa(status))
}

// cloudWebHandshake returns the HTTP status of a WebSocket upgrade to wsBase (stdlib only: core
// does not import a WebSocket library). A 101 body is the raw connection; it is closed at once.
// A redirect is not followed (a bot does not follow one either): the status and Location come back.
func cloudWebHandshake(ctx context.Context, wsBase, token string) (int, string, error) {
	u, err := url.Parse(wsBase)
	if err != nil {
		return 0, "", err
	}
	if u.Scheme == "wss" {
		u.Scheme = "https"
	} else {
		u.Scheme = "http"
	}
	ctx, cancel := context.WithTimeout(ctx, cloudWebTestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, "", err
	}
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(key))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location"), nil
}

var noRedirectClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func cloudWebTestText(lang string, r CloudWebTestResult, detail string) CloudWebTestResult {
	switch r.Code {
	case "ok":
		r.Message = tr3(lang, "连上了，token 对。", "接続できました。token も正しいです。", "Connected; the token is right.")
	case "unauthorized":
		r.Message = tr3(lang, "地址对，但 token 不对（"+detail+"）。", "アドレスは正しいですが、token が違います（"+detail+"）。", "The address is right but the token is wrong ("+detail+").")
		r.Fix = tr3(lang, "填这个平台给机器人用的 token（自建平台是启动时的 RH_BOT_TOKEN，没设就是 RH_HUB_TOKEN），注意别多复制空格。",
			"このプラットフォームのボット用 token を入れてください（自前のプラットフォームなら起動時の RH_BOT_TOKEN、未設定なら RH_HUB_TOKEN）。余分な空白に注意。",
			"Use the platform's bot token (for the self-hosted hub: RH_BOT_TOKEN it was started with, or RH_HUB_TOKEN if that is not set). Watch for extra spaces.")
	case "not_found":
		r.Message = tr3(lang, "这个地址有服务，但不是自建平台的机器人入口（"+detail+"）。", "このアドレスにサービスはありますが、自前プラットフォームのボット入口ではありません（"+detail+"）。", "Something answers at this address, but it is not the platform's bot endpoint ("+detail+").")
		r.Fix = tr3(lang, "填平台网页的地址（打开就是聊天页面的那个），不要带路径；端口别填错。",
			"プラットフォームの Web ページのアドレス（開くとチャット画面になるもの）を、パスなしで入れてください。ポートも確認してください。",
			"Enter the address of the platform's web page (the one that opens the chat), without a path; check the port.")
	case "unreachable":
		r.Message = tr3(lang, "连不上这个地址："+detail, "このアドレスに接続できません："+detail, "Cannot reach this address: "+detail)
		r.Fix = tr3(lang, "看地址和端口有没有写错、平台有没有在运行；在别的电脑上的平台要用那台电脑的地址，不能写 127.0.0.1。",
			"アドレスとポートが正しいか、プラットフォームが動いているかを確認してください。別のコンピューターのプラットフォームなら 127.0.0.1 ではなくそのコンピューターのアドレスを使います。",
			"Check the address and port, and that the platform is running. A platform on another computer needs that computer's address, not 127.0.0.1.")
	case "redirect":
		r.Message = tr3(lang, "这个地址把请求转到了别处（"+detail+"），机器人不会跟着跳。", "このアドレスは別の場所へ転送しています（"+detail+"）。ボットは転送先についていきません。",
			"This address redirects elsewhere ("+detail+"); bots do not follow redirects.")
		r.Fix = tr3(lang, "直接填跳转后的地址（常见：http 换成 https，或者少了/多了路径）。", "転送先のアドレスを直接入れてください（よくある例：http を https に、パスの過不足）。",
			"Enter the final address instead (often http → https, or a path too many / too few).")
	case "bad_url":
		r.Message = tr3(lang, "地址格式不对："+detail, "アドレスの形式が違います："+detail, "Not a valid address: "+detail)
		r.Fix = tr3(lang, "写成 http://主机:端口 或 https://域名。", "http://ホスト:ポート または https://ドメイン の形で入れてください。", "Use http://host:port or https://domain.")
	default:
		r.Message = tr3(lang, "平台回了意外的结果（"+detail+"）。", "プラットフォームが予期しない応答を返しました（"+detail+"）。", "The platform answered unexpectedly ("+detail+").")
		r.Fix = tr3(lang, "确认这个地址是自建平台；平台刚启动的话等几秒再测。", "このアドレスが自前のプラットフォームか確認してください。起動直後なら数秒待ってから再テストしてください。", "Make sure this is the platform's address; if it just started, wait a few seconds and test again.")
	}
	return r
}

// ── local hub ─────────────────────────────────────────────────

var hubSourceFS fs.FS

// RegisterHubSource registers the embedded role-household hub source (internal/rhhub). A build
// without it (go build without `make hubsrc`) can still connect to a hub, just not start one.
func RegisterHubSource(fsys fs.FS) { hubSourceFS = fsys }

func hubSourceAvailable() bool {
	if hubSourceFS == nil {
		return false
	}
	_, err := fs.Stat(hubSourceFS, "rh/hub.py")
	return err == nil
}

// localHubState is <data_dir>/hub/hub.json (0600): the hub this wizard started. Its presence also
// means cc-connect starts the hub again when it is not running (EnsureLocalHub at startup).
type localHubState struct {
	Port      int    `json:"port"`
	WebToken  string `json:"web_token"` // RH_HUB_TOKEN: signs in to the web page
	BotToken  string `json:"bot_token"` // RH_BOT_TOKEN: what the bots use (written into config.toml)
	StartedAt string `json:"started_at,omitempty"`
}

func localHubDir(dataDir string) string { return filepath.Join(dataDir, "hub") }

func loadLocalHubState(dataDir string) (localHubState, bool) {
	var s localHubState
	ok := readJSONFile(filepath.Join(localHubDir(dataDir), "hub.json"), &s) && s.Port > 0 && s.BotToken != ""
	return s, ok
}

func localHubURL(port int) string { return "http://127.0.0.1:" + strconv.Itoa(port) }

// LocalHubStatus is what the wizard shows for 「本机自建平台」. Tokens never leave the server except
// in OpenURL (the hub's own sign-in link, for the browser on this machine).
type LocalHubStatus struct {
	Running    bool   `json:"running"`
	URL        string `json:"url,omitempty"`
	Managed    bool   `json:"managed"`     // started by this wizard (<data_dir>/hub/hub.json)
	TokenKnown bool   `json:"token_known"` // the wizard fills the bot token in by itself
	OpenURL    string `json:"open_url,omitempty"`
	CanStart   bool   `json:"can_start"`
	Missing    string `json:"missing,omitempty"` // why it cannot start: "uv" | "source"
	Hint       string `json:"hint,omitempty"`
	LogFile    string `json:"log_file,omitempty"`
}

// GetLocalHubStatus: the hub this wizard started (token known), else whatever CWIP server answers
// on this machine's hub port (address known, token not: the user types it).
func GetLocalHubStatus(ctx context.Context, dataDir, lang string) LocalHubStatus {
	st := LocalHubStatus{}
	if s, ok := loadLocalHubState(dataDir); ok {
		st.Managed, st.TokenKnown, st.URL = true, true, localHubURL(s.Port)
		st.LogFile = filepath.Join(localHubDir(dataDir), "hub.log")
		if base, err := cloudWebWSBase(st.URL); err == nil {
			if code, _, err := cloudWebHandshake(ctx, base, s.BotToken); err == nil && code == http.StatusSwitchingProtocols {
				st.Running = true
				st.OpenURL = st.URL + "/#token=" + url.QueryEscape(s.WebToken)
			}
		}
	}
	if !st.Running {
		u := localHubURL(localHubPort)
		if base, err := cloudWebWSBase(u); err == nil && (!st.Managed || st.URL != u) {
			// no token: a CWIP server answers 401 (rh/cloudweb.py handle)
			if code, _, err := cloudWebHandshake(ctx, base, ""); err == nil && (code == http.StatusUnauthorized || code == http.StatusSwitchingProtocols) {
				st = LocalHubStatus{Running: true, URL: u}
			}
		}
	}
	if !st.Running {
		st.CanStart, st.Missing = localHubCanStart(dataDir)
	}
	st.Hint = localHubHint(lang, st)
	return st
}

// localHubCanStart only looks (the page polls it): a uv that is missing but can be downloaded counts, and
// startHubProcess downloads it.
func localHubCanStart(dataDir string) (bool, string) {
	if !hubSourceAvailable() {
		return false, "source"
	}
	if _, err := localHubUV(dataDir, false); err != nil {
		return false, "uv"
	}
	return true, ""
}

// localHubUV: uv on PATH or in the usual bin dirs (lookPath), else ensureUV's (PATH, <dataDir>/tools/uv,
// downloaded there). download=false only says whether one is there or can be downloaded.
func localHubUV(dataDir string, download bool) (string, error) {
	if uv, _, err := lookPath("uv"); err == nil {
		return uv, nil
	}
	if !download {
		if _, err := os.Stat(ownUV(dataDir)); err == nil {
			return ownUV(dataDir), nil
		}
		if uvAsset(runtime.GOOS, runtime.GOARCH) == "" {
			return "", fmt.Errorf("no uv build for %s/%s", runtime.GOOS, runtime.GOARCH)
		}
		return "", nil
	}
	return ensureUV(dataDir)
}

func localHubHint(lang string, st LocalHubStatus) string {
	switch {
	case st.Running && st.TokenKnown:
		return tr3(lang, "本机自建平台在运行，地址和 token 已自动填好。", "このマシンの自前プラットフォームが動いています。アドレスと token は自動で入れました。",
			"The self-hosted platform on this machine is running; address and token are filled in.")
	case st.Running:
		return tr3(lang, "本机 "+st.URL+" 有自建平台在跑，但不是向导启动的，不知道它的 token：填它的 token（启动时的 RH_BOT_TOKEN，没设就是 RH_HUB_TOKEN）。",
			"このマシンの "+st.URL+" で自前プラットフォームが動いていますが、ウィザードが起動したものではないため token が分かりません。その token（起動時の RH_BOT_TOKEN、未設定なら RH_HUB_TOKEN）を入れてください。",
			"A self-hosted platform is running at "+st.URL+" on this machine, but not one this wizard started, so its token is unknown: enter it (RH_BOT_TOKEN it was started with, or RH_HUB_TOKEN).")
	case st.CanStart && st.Managed:
		return tr3(lang, "向导之前启动过的本机自建平台现在没在跑：点「在本机启动」重新拉起来（地址和 token 不变）。",
			"以前ウィザードで起動したこのマシンのプラットフォームが今は動いていません。「このマシンで起動」で再起動できます（アドレスと token はそのまま）。",
			"The platform this wizard started earlier is not running: click \"Start on this machine\" to start it again (same address and token).")
	case st.CanStart:
		return tr3(lang, "本机还没有自建平台：点「在本机启动」，向导在这台电脑上起一个（只有本机能访问），地址和 token 自动填。第一次要联网下载 uv、Python 和依赖，约一两分钟。",
			"このマシンにはまだプラットフォームがありません。「このマシンで起動」を押すと、ウィザードがこのコンピューターに 1 つ立てます（このマシンからのみアクセス可）。アドレスと token は自動で入ります。初回は uv・Python・依存をダウンロードするので 1〜2 分ほどかかります。",
			"No platform on this machine yet: click \"Start on this machine\" and the wizard starts one here (this computer only), with address and token filled in. The first start downloads uv, Python and packages (a minute or two).")
	case st.Missing == "uv":
		return tr3(lang, "这台电脑的系统没有能自动下载的 uv（Python 的运行工具）：自己装好 uv 后点「重新检测」。也可以在下面填别人的平台。",
			"このマシンの OS 向けには自動でダウンロードできる uv（Python の実行ツール）がありません。uv を自分で入れてから「再検出」を押してください。下で他の人のプラットフォームを入れることもできます。",
			"There is no uv (a Python runner) this wizard can download for this system: install uv yourself, then click \"Detect again\". Or enter someone else's platform below.")
	default:
		return tr3(lang, "这个 bothouse 安装包里没带自建平台程序，不能在本机一键启动：请连别人的平台（下面填地址和 token），或者用 conest 仓库里的 role-household 自己起一个。",
			"この bothouse のパッケージにはプラットフォーム本体が入っていないため、ここでは起動できません。他の人のプラットフォームにつなぐか（下にアドレスと token）、conest リポジトリの role-household で自分で起動してください。",
			"This bothouse build does not include the platform, so it cannot start one here: connect to someone else's (address and token below), or run role-household from the conest repo yourself.")
	}
}

// Python packages the hub needs (rh/hub.py → aiohttp; rh/webpush.py → cryptography). Nothing else
// it imports is outside the standard library (2026-10-21 实测：只装这两个，hub 起得来、bot 能连)。
// 来源：role-household/uv.lock 锁定的版本 aiohttp 3.14.5、cryptography 50.0.2；Python ≥ 3.11 来自 pyproject.toml
// requires-python（rh/config.py 用 tomllib）。
var localHubUVArgs = []string{"run", "--no-project", "--python", ">=3.11",
	"--with", "aiohttp==3.14.5", "--with", "cryptography==50.0.2", "python", "-m", "rh.hub"}

// 来源：2026-10-21 本机实测，依赖已缓存时 6 秒能连；第一次要下载 Python 和依赖，留 90 秒（实现者定）。
// #1499 之后它只是兜底：代理连不上时不再等满（见 localHubProxyFailure）。
var localHubStartWait = 90 * time.Second

// localHubNoProxy: hosts the hub's own start works on locally. 来源：issue #1499 实测（2026-11-10，Windows 11）：
// 系统代理（WinINET ProxyServer=127.0.0.1:7897）指向一个没在监听的端口时，uv 拉 pypi 包走这条死代理，
// 连满 90 秒才失败（os error 10061）；直连 pypi.org 是通的。NO_PROXY 同时也给 uv 缓存里的 Python 用。
const localHubNoProxy = "127.0.0.1,localhost"

// localHubNoProxyValue: the user's own NO_PROXY kept, with the local hosts added (a user who already
// bypasses their intranet must not lose that when the hub starts).
func localHubNoProxyValue() string {
	seen := map[string]bool{}
	var hosts []string
	add := func(list string) {
		for _, h := range strings.Split(list, ",") {
			if h = strings.TrimSpace(h); h != "" && !seen[strings.ToLower(h)] {
				seen[strings.ToLower(h)] = true
				hosts = append(hosts, h)
			}
		}
	}
	for _, v := range []string{os.Getenv("NO_PROXY"), os.Getenv("no_proxy")} {
		add(v)
	}
	add(localHubNoProxy)
	return strings.Join(hosts, ",")
}

// localHubEnv is the env for the hub's uv: the tokens, UTF-8 output, and #1499's local bypass of the
// system proxy (uv reads the Windows registry proxy when the env says nothing).
func localHubEnv(dataDir, uv string, s *localHubState) []string {
	// PYTHONIOENCODING：stdout 接到日志文件时 Windows 的 Python 默认按 cp1252 写，hub 打印中文启动行就崩（PR #5 Windows 实测）
	noProxy := localHubNoProxyValue()
	env := []string{"RH_HUB_TOKEN=" + s.WebToken, "RH_BOT_TOKEN=" + s.BotToken, "PYTHONIOENCODING=utf-8",
		"NO_PROXY=" + noProxy, "no_proxy=" + noProxy}
	if uv == ownUV(dataDir) {
		// uvOwnEnv, only for the uv we downloaded：only-managed，uv 不去跑 PATH 上的 /usr/bin/python3（干净 Mac 上是
		// 装开发工具的桩）；Python 装在 <data_dir>/tools/python，和 gate 共用。用户自己的 uv 照旧用用户的 Python 和 uv.toml（镜像）。
		env = append(uvOwnEnv(dataDir), env...)
	}
	return MergeEnv(os.Environ(), env)
}

// hubProxyHint matches the lines uv/aiohttp print when a proxy they were told to use is not there:
// issue #1499's log had "tunnel error: failed to create underlying connection", "tcp connect error"
// and Windows' "由于目标计算机积极拒绝，无法连接。 (os error 10061)". No bare "proxy": a hub that starts
// fine must never be reported as a proxy failure.
var hubProxyHintRE = regexp.MustCompile(`(?i)tunnel error|tcp connect error|os error 10061|actively refused|积极拒绝`)

// localHubProxyFailure: a start that failed on a proxy is reported right away instead of after the whole
// wait: the log already says the proxy is dead, and 90 more seconds tell the user nothing (#1499).
func localHubProxyFailure(lang, logFile string) error {
	return fmt.Errorf("%s %s", tr3(lang,
		"自建平台起不来：系统代理连不上（uv 拉包时走到了代理上）。关掉系统代理，或把 127.0.0.1、localhost 加进代理的例外后重试。日志：",
		"プラットフォームが起動しません：システムのプロキシに接続できません（uv の取得がプロキシ経由になっています）。システムプロキシを切るか、127.0.0.1 と localhost を例外に追加してから再試行してください。ログ：",
		"The platform did not start: the system proxy cannot be reached (uv's downloads went through it). Turn the system proxy off, or add 127.0.0.1 and localhost to its exceptions, then retry. Log:"),
		logFile+tailFile(logFile, 600))
}

// StartLocalHub starts the hub on 127.0.0.1 from the embedded source: tokens and port are kept
// in <data_dir>/hub/hub.json (an earlier start's are reused), data in <data_dir>/hub/hub.sqlite3,
// log in <data_dir>/hub/hub.log. The process is detached, so restarting cc-connect does not stop it.
func StartLocalHub(ctx context.Context, dataDir, lang string) (LocalHubStatus, error) {
	if ok, missing := localHubCanStart(dataDir); !ok {
		st := LocalHubStatus{Missing: missing}
		return st, errors.New(localHubHint(lang, st))
	}
	if st := GetLocalHubStatus(ctx, dataDir, lang); st.Running && st.Managed {
		return st, nil
	}
	s, had := loadLocalHubState(dataDir)
	if !had {
		// 来源：实现者定，24 字节随机数（48 个十六进制字符），比管理口令的 16 字节长一些
		s = localHubState{WebToken: GenerateToken(24), BotToken: GenerateToken(24), Port: pickHubPort()}
	} else if !portFree(s.Port) {
		// Its port is in use. Never start a second hub on the same hub.sqlite3, and never move to
		// another port (config.toml's ws_url points at this one): find out who holds it.
		return localHubPortTaken(ctx, dataDir, lang, s)
	}
	// uv is downloaded first when there is none: the wait below starts after that.
	uv, err := localHubUV(dataDir, true)
	if err != nil {
		return LocalHubStatus{Missing: "uv"}, fmt.Errorf("%s %v", tr3(lang,
			"下载 uv（Python 的运行工具）失败：检查网络后再点「在本机启动」，或者自己装好 uv 后点「重新检测」。原始报错：",
			"uv（Python の実行ツール）のダウンロードに失敗しました。ネットワークを確認して「このマシンで起動」をもう一度押すか、uv を自分で入れてから「再検出」を押してください。元のエラー：",
			"Downloading uv (a Python runner) failed: check the network and click \"Start on this machine\" again, or install uv yourself and click \"Detect again\". Original error:"), err)
	}
	// where this start begins to write hub.log (it is appended to, never truncated)
	logStart := fileSizeOf(filepath.Join(localHubDir(dataDir), "hub.log"))
	if err := startHubProcess(dataDir, uv, &s); err != nil {
		return LocalHubStatus{}, err
	}
	wait := localHubStartWait
	if uv == ownUV(dataDir) {
		// our own uv: the first start also downloads Python into <data_dir>/tools/python (the hint says a
		// minute or two). 来源：实现者定，放宽到 3 倍
		wait *= 3
	}
	secs := strconv.Itoa(int(wait.Round(time.Second) / time.Second))
	base, _ := cloudWebWSBase(localHubURL(s.Port))
	logFile := filepath.Join(localHubDir(dataDir), "hub.log")
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if code, _, err := cloudWebHandshake(ctx, base, s.BotToken); err == nil && code == http.StatusSwitchingProtocols {
			return GetLocalHubStatus(ctx, dataDir, lang), nil
		}
		// #1499: the log already says the proxy is dead → report that instead of waiting out the clock.
		// Only what this start appended: hub.log is never truncated, so an earlier run's proxy error
		// must not fail a retry that is fine now.
		if hubProxyHintRE.MatchString(sinceStart(logFile, logStart, 600)) {
			return LocalHubStatus{LogFile: logFile}, localHubProxyFailure(lang, logFile)
		}
		select {
		case <-ctx.Done():
			return LocalHubStatus{}, ctx.Err()
		case <-time.After(500 * time.Millisecond): // 来源：实现者定，轮询间隔
		}
	}
	return LocalHubStatus{LogFile: logFile}, fmt.Errorf("%s %s", tr3(lang, "自建平台没在 "+secs+" 秒内起来，看日志：", "プラットフォームが "+secs+" 秒以内に起動しませんでした。ログ：",
		"The platform did not come up within "+secs+" seconds; see the log:"), logFile+tailFile(logFile, 600))
}

// localHubPortTaken: hub.json's port is in use. Asked with our bot token:
//   - 101: our hub, it answers now → running;
//   - 401/403: a hub, but not with our token → someone else's platform here (address only, like
//     GetLocalHubStatus's unmanaged case);
//   - any other HTTP answer, or a non-timeout network error → another program holds the port: error + fix;
//   - a timeout → our hub, too busy to answer → running (the apply-time test checks again).
func localHubPortTaken(ctx context.Context, dataDir, lang string, s localHubState) (LocalHubStatus, error) {
	u := localHubURL(s.Port)
	port := strconv.Itoa(s.Port)
	base, _ := cloudWebWSBase(u)
	code, _, err := cloudWebHandshake(ctx, base, s.BotToken)
	var ne net.Error
	switch {
	case err == nil && code == http.StatusSwitchingProtocols:
		return GetLocalHubStatus(ctx, dataDir, lang), nil
	case err == nil && (code == http.StatusUnauthorized || code == http.StatusForbidden):
		st := LocalHubStatus{Running: true, URL: u}
		st.Hint = localHubHint(lang, st)
		return st, nil
	case err != nil && (errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout()):
		return LocalHubStatus{Running: true, Managed: true, TokenKnown: true, URL: u, OpenURL: u + "/#token=" + url.QueryEscape(s.WebToken),
			LogFile: filepath.Join(localHubDir(dataDir), "hub.log"),
			Hint: tr3(lang, "向导之前起的平台在端口 "+port+" 上，但这次没及时回应（可能正忙），按在运行处理。保存时会再测一次连接。",
				"以前ウィザードが起動したプラットフォームがポート "+port+" にありますが、今回は応答が間に合いませんでした（混んでいる可能性があります）。動いているものとして扱い、保存時にもう一度接続をテストします。",
				"The platform this wizard started is on port "+port+" but did not answer in time (maybe busy): treated as running. Saving tests the connection again.")}, nil
	}
	detail := "HTTP " + strconv.Itoa(code)
	if err != nil {
		detail = err.Error()
	}
	return LocalHubStatus{}, errors.New(tr3(lang,
		"端口 "+port+" 被别的程序占着（"+detail+"），向导之前起的平台用的就是这个端口。关掉占用它的程序（查是谁：macOS / Linux 运行 lsof -i :"+port+"，Windows 运行 netstat -ano | findstr :"+port+"），再点「在本机启动」。",
		"ポート "+port+" を別のプログラムが使っています（"+detail+"）。以前ウィザードが起動したプラットフォームはこのポートを使います。使っているプログラムを止めてから（確認方法：macOS / Linux は lsof -i :"+port+"、Windows は netstat -ano | findstr :"+port+"）「このマシンで起動」を押してください。",
		"Port "+port+" is held by another program ("+detail+"); the platform this wizard started uses that port. Stop that program (find it: lsof -i :"+port+" on macOS / Linux, netstat -ano | findstr :"+port+" on Windows), then click \"Start on this machine\"."))
}

// EnsureLocalHub (cc-connect startup): the hub this wizard started is started again when it is
// not running (after a reboot, or when a service manager stopped it with cc-connect).
func EnsureLocalHub(ctx context.Context, dataDir string) {
	s, ok := loadLocalHubState(dataDir)
	if !ok {
		return
	}
	base, _ := cloudWebWSBase(localHubURL(s.Port))
	if code, _, err := cloudWebHandshake(ctx, base, s.BotToken); err == nil && code == http.StatusSwitchingProtocols {
		return
	}
	if ok, missing := localHubCanStart(dataDir); !ok {
		slog.Warn("local hub: not running and cannot be started", "missing", missing)
		return
	}
	if !portFree(s.Port) {
		slog.Warn("local hub: its port is taken by something else", "port", s.Port)
		return
	}
	uv, err := localHubUV(dataDir, true)
	if err != nil {
		slog.Warn("local hub: no uv", "error", err)
		return
	}
	if err := startHubProcess(dataDir, uv, &s); err != nil {
		slog.Warn("local hub: start failed", "error", err)
		return
	}
	slog.Info("local hub: started", "url", localHubURL(s.Port))
}

// startHubProcess runs uv (localHubUV's) on the unpacked hub source.
func startHubProcess(dataDir, uv string, s *localHubState) error {
	dir := localHubDir(dataDir)
	src := filepath.Join(dir, "src")
	if err := extractHubSource(src); err != nil {
		return fmt.Errorf("unpack hub: %w", err)
	}
	s.StartedAt = time.Now().Format(time.RFC3339)
	if err := writeJSONFile(filepath.Join(dir, "hub.json"), s, 0o600); err != nil {
		return err
	}
	logf, err := os.OpenFile(filepath.Join(dir, "hub.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	args := append(append([]string{}, localHubUVArgs...), "--host", "127.0.0.1", "--port", strconv.Itoa(s.Port),
		"--db", filepath.Join(dir, "hub.sqlite3"))
	cmd := exec.Command(uv, args...)
	cmd.Dir = src
	cmd.Env = localHubEnv(dataDir, uv, s)
	cmd.Stdout, cmd.Stderr = logf, logf
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // reap it if it exits while cc-connect runs
	return nil
}

// extractHubSource writes the embedded hub source to dir (files are overwritten: a new
// cc-connect brings its own hub version).
func extractHubSource(dir string) error {
	return fs.WalkDir(hubSourceFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "__pycache__" { // left by running the hub from the bundle dir in development
			return fs.SkipDir
		}
		target := filepath.Join(dir, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := fs.ReadFile(hubSourceFS, p)
		if err != nil {
			return err
		}
		return AtomicWriteFile(target, b, 0o644)
	})
}

// portFree: nothing on this machine listens on port. Only loopback is touched: binding the
// wildcard address, even for a moment, makes Windows Firewall ask to allow this program on the
// network. A 127.0.0.1 bind fails when a 127.0.0.1 or (on Windows) a wildcard listener holds the
// port; macOS lets a 127.0.0.1 bind share a port with *:port, so a dial on 127.0.0.1 and [::1]
// catches that wildcard listener (#1961).
func portFree(port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	l.Close()
	return !loopbackTaken(port)
}

// pickHubPort: the hub's own default port when free, else one the OS hands out.
func pickHubPort() int { return PickFreePort(localHubPort) }

// PickFreePort: preferred when nothing listens on it, else a free port the OS hands out (the
// hub, the setup wizard's 9820 and the gate's 9930 all pick this way). The OS picks on 127.0.0.1
// (never the wildcard address, see portFree) and portFree confirms nothing answers on it on
// [::1] or a wildcard listener either (#1961).
func PickFreePort(preferred int) int {
	if preferred > 0 && portFree(preferred) {
		return preferred
	}
	last := preferred
	for range 8 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			break
		}
		p := l.Addr().(*net.TCPAddr).Port
		l.Close()
		if portFree(p) {
			return p
		}
		last = p
	}
	return last
}

func tailFile(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return "\n" + string(b)
}

// fileSizeOf: where a file ends now, 0 when it does not exist yet (hub.log is appended to by every start).
func fileSizeOf(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// sinceStart: the part of path written after offset, at most the last n bytes of it.
func sinceStart(path string, offset int64, n int) string {
	b, err := os.ReadFile(path)
	if err != nil || int64(len(b)) <= offset {
		return ""
	}
	b = b[offset:]
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(b)
}

// ── HTTP ──────────────────────────────────────────────────────

// The hub's sign-in link (OpenURL, carries its web token) only goes to a browser on this machine.
func (m *ManagementServer) handleSetupCloudWebLocal(w http.ResponseWriter, r *http.Request) {
	st := GetLocalHubStatus(r.Context(), m.wizardDataDir, r.URL.Query().Get("lang"))
	if !loopbackRequest(r) {
		st.OpenURL = ""
	}
	mgmtJSON(w, http.StatusOK, st)
}

func loopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (m *ManagementServer) handleSetupCloudWebStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lang string `json:"lang"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	st, err := StartLocalHub(r.Context(), m.wizardDataDir, req.Lang)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !loopbackRequest(r) {
		st.OpenURL = ""
	}
	mgmtJSON(w, http.StatusOK, st)
}

// handleSetupCloudWebTest (POST /setup/cloudweb/test {url, token, lang}): an empty token for the
// hub this wizard started uses its bot token.
func (m *ManagementServer) handleSetupCloudWebTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL   string `json:"url"`
		Token string `json:"token"`
		Lang  string `json:"lang"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	u, tok := resolveCloudWeb(m.wizardDataDir, req.URL, req.Token)
	mgmtJSON(w, http.StatusOK, TestCloudWeb(r.Context(), u, tok, req.Lang))
}

// resolveCloudWeb fills an empty url / token from the hub this wizard started.
func resolveCloudWeb(dataDir, rawURL, token string) (string, string) {
	rawURL, token = strings.TrimSpace(rawURL), strings.TrimSpace(token)
	if s, ok := loadLocalHubState(dataDir); ok {
		local := localHubURL(s.Port)
		if rawURL == "" {
			rawURL = local
		}
		if token == "" && sameCloudWebHub(rawURL, local) {
			token = s.BotToken
		}
	}
	return rawURL, token
}

// ResolveCloudWeb is resolveCloudWeb for the command line: `module add cloud_web` fills the two
// parameters from this machine's wizard-started platform first, so it can name the ones that are
// really missing (#814 review) instead of letting the apply fail with a prose error.
func ResolveCloudWeb(dataDir, rawURL, token string) (string, string) {
	return resolveCloudWeb(dataDir, rawURL, token)
}

// ── team line in the persona ──────────────────────────────────

// teamMarker starts the one-line team section the wizard keeps in the persona of each member of a
// team on the self-hosted platform, the same way as the reply-language line (WithReplyLanguage):
// the lead has to know whom it can hand work to, and by what name, to @ them in the channel.
const teamMarker = "<!-- conest:team -->"

// WithTeam replaces the line after the team marker, or appends marker + line when there is none.
func WithTeam(persona, line string) string {
	eol := "\n"
	if strings.Contains(persona, "\r\n") {
		eol = "\r\n"
	}
	if i := strings.Index(persona, teamMarker); i >= 0 {
		rest := strings.TrimPrefix(strings.TrimPrefix(persona[i+len(teamMarker):], "\r"), "\n")
		after := ""
		if j := strings.Index(rest, "\n"); j >= 0 {
			after = rest[j+1:]
		}
		return persona[:i] + teamMarker + eol + line + eol + after
	}
	persona = strings.TrimRight(persona, "\r\n")
	if persona != "" {
		persona += eol + eol
	}
	return persona + teamMarker + eol + line + eol
}

// cloudWebTeamLine: who is on the team and how hand-offs work, for member self. The persona may be
// shared with Discord (a reused Discord bot also joins the platform), so the line says it is about
// the self-hosted platform. Names lose line breaks: one line under the marker (WithTeam).
// The line is a roster only: who leads now and what the lead and the members each do come from the
// bridge's duty layer (roleDutyLayer), so a lead switch needs no persona edit (user 2026-11-10).
func cloudWebTeamLine(lang string, team []SetupTeamEntry, fallback, self string) string {
	leadName := ""
	var others []string
	for _, t := range team {
		if t.Project == fallback {
			leadName = oneLine(t.Name)
		}
		if t.Project != self {
			others = append(others, oneLine(t.Name))
		}
	}
	you, youJA, youEN := "", "", ""
	if self == fallback {
		you, youJA, youEN = "（就是你）", "（あなたです）", " (that is you)"
	}
	return tr3(lang,
		"在自建平台上，你在一个团队里，队友有："+strings.Join(others, "、")+"（都在同一个频道里），按配置默认的主角色是「"+leadName+"」"+you+"。叫谁就在频道里写「@名字」加上要说的事；被 @ 派活的，做完后最终回复会自动 @ 回派活的人。CLI 自带的子 agent、多 agent 工具叫不到队友。谁当主角色、主角色和副手各自怎么干活，以桥附上的团队职责层为准（每个会话第一轮附，内容变了再附）。",
		"自前プラットフォームでは、あなたはチームの一員です。仲間："+strings.Join(others, "、")+"（同じチャンネルにいます）。設定上の既定のリーダーは「"+leadName+"」"+youJA+"です。呼ぶときはチャンネルで「@名前」と書いて内容を伝えてください。@ で任された仕事の最終回答には自動で依頼者への @ が付きます。CLI 内蔵のサブエージェントやマルチエージェント機能は仲間に届きません。誰がリーダーか、リーダーとメンバーがそれぞれどう動くかは、ブリッジが毎ターン付けるチームの役割層に従ってください。",
		"On the self-hosted platform you are on a team; teammates: "+strings.Join(others, ", ")+" (all in the same channel); by configuration the default primary role is \""+leadName+"\""+youEN+". To call one, write \"@name\" and the message in the channel; when you are @-ed with work, your final answer goes back to whoever asked with an @ automatically. The CLI's own sub-agent and multi-agent tools cannot reach your teammates. Who leads now, and how the primary role and the members each work, follow the team duty layer the bridge attaches (on the first turn of each session, and again when it changes).")
}

// oneLine joins a name's lines with spaces.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// withQueryParam appends key=value to a URL as written, leaving everything else in it as it was
// (no re-encoding or re-ordering of the other parameters).
func withQueryParam(raw, key, value string) string {
	frag := ""
	if i := strings.Index(raw, "#"); i >= 0 {
		raw, frag = raw[:i], raw[i:]
	}
	sep := "?"
	if strings.Contains(raw, "?") {
		sep = "&"
		if strings.HasSuffix(raw, "?") || strings.HasSuffix(raw, "&") {
			sep = ""
		}
	}
	return raw + sep + url.QueryEscape(key) + "=" + url.QueryEscape(value) + frag
}

// The team step says what happened to each member's persona: the team line is kept up to date
// even when "edit this bot's persona" was not ticked (it is only that one marked line; the lead
// needs it to know whom to hand work to), and a hand-written persona without a wizard marker is
// not touched at all.
func stepTeamLineWritten(lang, name, path string) string {
	name = oneLine(name)
	return tr3(lang,
		"「"+name+"」的人设里更新了队伍那一行（"+path+"，<!-- conest:team --> 下面那行）。没勾「改人设」也会更新这一行，人设其余内容不动。",
		"「"+name+"」のペルソナでチームの行を更新しました（"+path+"、<!-- conest:team --> の次の行）。「ペルソナを編集」にチェックしていなくてもこの行だけは更新し、ほかの内容は変えません。",
		"Updated the team line in \""+name+"\"'s persona ("+path+", the line under <!-- conest:team -->). This one line is kept up to date even without \"edit persona\"; the rest of the persona is unchanged.")
}

func stepTeamLineSkipped(lang, name, path string) string {
	name = oneLine(name)
	return tr3(lang,
		"「"+name+"」的人设是自己写的（"+path+" 里没有向导的标记），没写队伍那一行，原样不动：要它知道队伍，在人设里自己写上，或在向导里勾「改这个机器人现有的人设」重新生成。",
		"「"+name+"」のペルソナは手書きです（"+path+" にウィザードの印がありません）。チームの行は書かず、そのままにしました。チームを知らせるには自分で書き足すか、ウィザードで「このボットの既存ペルソナを編集する」にチェックして作り直してください。",
		"\""+name+"\"'s persona is hand-written (no wizard marker in "+path+"), so no team line was added and it is left as is: to tell it about the team, write it in yourself, or tick \"Edit this bot's existing persona\" in the wizard to regenerate it.")
}
