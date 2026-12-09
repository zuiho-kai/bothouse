using System;
using System.Collections.Generic;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.IO;
using System.Net;
using System.Text;
using System.Text.RegularExpressions;
using System.Windows.Forms;

namespace BothouseWindowShell
{
    /// <summary>
    /// 「设置」窗口：给不懂代码的用户看。
    /// 只显示人话：每个角色叫什么、用哪个 AI、是否在线、连的什么平台。
    /// 不做 YAML/TOML 编辑，需要改配置时提供「打开配置文件夹」和「去管理面板加角色」。
    /// </summary>
    internal sealed class SettingsDialog : Form
    {
        private const string AgentDsh = "DeepSeek Harness (DSH)";
        private const string AgentCodex = "OpenAI Codex";
        private const string AgentClaude = "Claude Code";
        private const string AgentGemini = "Google Gemini";
        private const string AgentOpenCode = "OpenCode";

        internal static readonly Color BgLightColor = Color.FromArgb(248, 250, 252);
        internal static readonly Color BgDarkColor = Color.FromArgb(32, 36, 42);
        internal static readonly Color CardLightColor = Color.White;
        internal static readonly Color CardDarkColor = Color.FromArgb(44, 49, 57);
        internal static readonly Color TextLightColor = Color.FromArgb(24, 28, 36);
        internal static readonly Color TextDarkColor = Color.FromArgb(240, 244, 250);
        internal static readonly Color SubLightColor = Color.FromArgb(100, 110, 125);
        internal static readonly Color SubDarkColor = Color.FromArgb(160, 170, 185);
        internal static readonly Color BorderLightColor = Color.FromArgb(220, 226, 234);
        internal static readonly Color BorderDarkColor = Color.FromArgb(62, 68, 78);
        internal static readonly Color OkGreenColor = Color.FromArgb(34, 160, 90);
        internal static readonly Color OffGrayColor = Color.FromArgb(150, 156, 166);
        private static readonly Color Accent = Color.FromArgb(24, 108, 208);

        private readonly bool _dark;
        private readonly Panel _list;
        private readonly Label _status;
        private readonly string _configPath;
        private readonly int _scale;
        private readonly List<ToolTip> _tips = new List<ToolTip>();

        public SettingsDialog(bool dark, int scale, string configPath)
        {
            _dark = dark;
            _scale = scale;
            _configPath = configPath;

            Text = "设置 · bothouse";
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = false;
            MinimizeBox = false;
            StartPosition = FormStartPosition.CenterParent;
            ClientSize = new Size(S(700), S(700));
            BackColor = dark ? BgDarkColor : BgLightColor;
            Font = new Font("Microsoft YaHei UI", 9.5f);

            var title = new Label();
            title.Text = "设置";
            title.Font = new Font("Microsoft YaHei UI", 16f, FontStyle.Bold);
            title.ForeColor = dark ? TextDarkColor : TextLightColor;
            title.SetBounds(S(24), S(20), S(500), S(34));

            var subtitle = new Label();
            subtitle.Text = "这里能看到有哪些角色、它们用什么 AI、是否在线。";
            subtitle.ForeColor = dark ? SubDarkColor : SubLightColor;
            subtitle.SetBounds(S(24), S(56), S(640), S(22));

            _status = new Label();
            _status.Text = "正在读取…";
            _status.ForeColor = dark ? SubDarkColor : SubLightColor;
            _status.SetBounds(S(24), S(80), S(640), S(20));

            _list = new Panel();
            _list.SetBounds(S(24), S(104), S(652), S(300));
            _list.BackColor = dark ? BgDarkColor : BgLightColor;
            _list.AutoScroll = true;

            Button btnRefresh = MakeButton("刷新", S(24), S(418), S(88));
            btnRefresh.Click += delegate { LoadRoles(); };

            Button btnChannel = MakeButton("打开频道", S(120), S(418), S(100));
            btnChannel.Click += delegate { DialogResult = DialogResult.OK; Close(); };

            Button btnPanel = MakeButton("加角色", S(228), S(418), S(96));
            btnPanel.Click += delegate
            {
                try { System.Diagnostics.Process.Start("http://127.0.0.1:9820/"); }
                catch (Exception ex) { MessageBox.Show(this, "打不开浏览器：" + ex.Message); }
            };

            Button btnAgents = MakeButton("支持的 AI（17 种）", S(332), S(418), S(160));
            btnAgents.Click += delegate { AgentListDialog.Show(this, _dark, _scale); };

            Button btnClose = MakeButton("关闭", S(596), S(418), S(80));
            btnClose.Click += delegate { Close(); };

            var tipLine = new Label();
            tipLine.Text = "想加角色？点「加角色」按向导走，不用改文件。\r\n" +
                           "想知道支持哪些 AI？点「支持的 AI」看全部 17 种和安装方法。";
            tipLine.ForeColor = dark ? SubDarkColor : SubLightColor;
            tipLine.SetBounds(S(24), S(460), S(652), S(50));

            // 底部：常用操作提示卡
            var helpCard = new Panel();
            helpCard.SetBounds(S(24), S(516), S(652), S(160));
            helpCard.BackColor = dark ? CardDarkColor : CardLightColor;
            helpCard.Paint += delegate(object s, PaintEventArgs e)
            {
                e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
                using (GraphicsPath path = RoundRect(new Rectangle(0, 0, helpCard.Width - 1, helpCard.Height - 1), S(8)))
                using (Pen pen = new Pen(dark ? BorderDarkColor : BorderLightColor))
                    e.Graphics.DrawPath(pen, path);
            };

            var helpTitle = new Label();
            helpTitle.Text = "常见问题";
            helpTitle.Font = new Font("Microsoft YaHei UI", 10.5f, FontStyle.Bold);
            helpTitle.ForeColor = dark ? TextDarkColor : TextLightColor;
            helpTitle.SetBounds(S(16), S(12), S(400), S(24));

            var helpBody = new Label();
            helpBody.Text =
                "· 想换个 AI 回复？点「加角色」，向导里选别的 AI 就行，原来的角色不受影响。\r\n" +
                "· 角色离线？点「刷新」；还是离线说明对应的 AI 工具没登录，去终端登录一次。\r\n" +
                "· 频道页目前只有深色（管理面板可切换）——已反馈给 bothouse 官方（#2908），等待支持。";
            helpBody.ForeColor = dark ? SubDarkColor : SubLightColor;
            helpBody.Font = new Font("Microsoft YaHei UI", 9f);
            helpBody.SetBounds(S(16), S(40), S(620), S(110));

            helpCard.Controls.Add(helpTitle);
            helpCard.Controls.Add(helpBody);
            Controls.Add(helpCard);

            Controls.Add(title);
            Controls.Add(subtitle);
            Controls.Add(_status);
            Controls.Add(_list);
            Controls.Add(btnRefresh);
            Controls.Add(btnChannel);
            Controls.Add(btnPanel);
            Controls.Add(btnAgents);
            Controls.Add(btnClose);
            Controls.Add(tipLine);

            Shown += delegate { LoadRoles(); };
        }

        private int S(int value) { return value * _scale; }

        private Button MakeButton(string text, int left, int top, int width)
        {
            var b = new Button();
            b.Text = text;
            b.FlatStyle = FlatStyle.Flat;
            b.FlatAppearance.BorderSize = 1;
            b.FlatAppearance.BorderColor = _dark ? BorderDarkColor : BorderLightColor;
            b.BackColor = _dark ? CardDarkColor : CardLightColor;
            b.ForeColor = _dark ? TextDarkColor : TextLightColor;
            b.SetBounds(left, top, width, S(34));
            b.Cursor = Cursors.Hand;
            return b;
        }

        private void OpenConfigFolder()
        {
            try
            {
                string cfg = FindConfig();
                if (cfg != null) System.Diagnostics.Process.Start("explorer.exe", "/select,\"" + cfg + "\"");
                else MessageBox.Show(this, "没找到配置文件。", "bothouse");
            }
            catch (Exception ex) { MessageBox.Show(this, "打不开：" + ex.Message); }
        }

        private string FindConfig()
        {
            return _configPath;
        }

        // ---------------------------------------------------------------- roles --
        private sealed class RoleInfo
        {
            public string Name = "";
            public string DisplayName = "";
            public string AgentType = "";
            public string Model = "";
            public bool Online;
            public string Task = "";
            public List<string> Platforms = new List<string>();
        }

        private void LoadRoles()
        {
            _list.Controls.Clear();
            _status.Text = "正在读取角色…";

            List<RoleInfo> roles = null;
            string error = null;
            try { roles = FetchRoles(); }
            catch (Exception ex) { error = ex.GetType().Name; }

            if (roles == null || roles.Count == 0)
            {
                roles = ReadFromConfig();
            }

            if (roles == null || roles.Count == 0)
            {
                _status.Text = "还没有角色";
                ShowEmptyState();
                return;
            }

            _status.Text = "共 " + roles.Count + " 个角色" + (error != null ? "（离线读取，显示配置文件内容）" : "");
            int top = 0;
            foreach (RoleInfo r in roles)
            {
                Panel card = BuildRoleCard(r, top);
                _list.Controls.Add(card);
                top += card.Height + S(10);
            }
        }

        private void ShowEmptyState()
        {
            var box = new Label();
            box.Text = "现在一个角色都没有。\r\n\r\n" +
                       "角色就是住在这个频道里的 AI 助手。\r\n" +
                       "点下面的「去管理面板加角色」，按向导选一个 AI，几分钟就有第一个角色了。";
            box.ForeColor = _dark ? SubDarkColor : SubLightColor;
            box.Font = new Font("Microsoft YaHei UI", 10f);
            box.SetBounds(S(8), S(20), S(620), S(140));
            _list.Controls.Add(box);
        }

        private Panel BuildRoleCard(RoleInfo role, int top)
        {
            var card = new Panel();
            card.SetBounds(0, top, S(632), S(96));
            card.BackColor = _dark ? CardDarkColor : CardLightColor;
            card.Paint += delegate(object s, PaintEventArgs e)
            {
                e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
                Rectangle r = new Rectangle(0, 0, card.Width - 1, card.Height - 1);
                using (GraphicsPath path = RoundRect(r, S(8)))
                using (Pen pen = new Pen(_dark ? BorderDarkColor : BorderLightColor))
                    e.Graphics.DrawPath(pen, path);
            };

            var dot = new Label();
            dot.Text = "●";
            dot.Font = new Font("Segoe UI", 13f);
            dot.ForeColor = role.Online ? OkGreenColor : OffGrayColor;
            dot.SetBounds(S(16), S(16), S(20), S(20));

            var name = new Label();
            string shown = role.DisplayName.Length > 0 ? role.DisplayName : role.Name;
            name.Text = shown;
            name.Font = new Font("Microsoft YaHei UI", 11.5f, FontStyle.Bold);
            name.ForeColor = _dark ? TextDarkColor : TextLightColor;
            name.SetBounds(S(40), S(14), S(300), S(26));

            if (role.DisplayName.Length > 0 && role.DisplayName != role.Name)
            {
                var idHint = new Label();
                idHint.Text = role.Name;
                idHint.Font = new Font("Segoe UI", 8f);
                idHint.ForeColor = _dark ? Color.FromArgb(120, 128, 140) : Color.FromArgb(150, 158, 170);
                idHint.SetBounds(S(40) + TextRenderer.MeasureText(name.Text,
                    new Font("Microsoft YaHei UI", 11.5f, FontStyle.Bold)).Width + S(8), S(20), S(120), S(18));
                card.Controls.Add(idHint);
            }

            var agent = new Label();
            string modelText = ShortModel(role.Model);
            agent.Text = "AI：" + FriendlyAgent(role.AgentType) + (modelText.Length > 0 ? "  ·  " + modelText : "");
            agent.ForeColor = _dark ? SubDarkColor : SubLightColor;
            agent.SetBounds(S(40), S(44), S(360), S(20));

            var state = new Label();
            if (role.Online)
                state.Text = role.Task.Length > 0 && role.Task != "空闲" ? "在线 · " + role.Task : "在线 · 空闲";
            else
                state.Text = "离线";
            state.ForeColor = role.Online ? OkGreenColor : OffGrayColor;
            state.SetBounds(S(40), S(66), S(300), S(20));

            if (role.Platforms.Count > 0)
            {
                var plat = new Label();
                var names = new List<string>();
                foreach (string pf in role.Platforms) names.Add(FriendlyPlatform(pf));
                plat.Text = "接入：" + string.Join("、", names.ToArray());
                plat.ForeColor = _dark ? SubDarkColor : SubLightColor;
                plat.SetBounds(S(400), S(44), S(216), S(20));
                card.Controls.Add(plat);
            }

            card.Controls.Add(dot);
            card.Controls.Add(name);
            card.Controls.Add(agent);
            card.Controls.Add(state);
            return card;
        }

        // "ustc-techer/deepseek-flash" -> "deepseek-flash"；空值返回空
        private static string ShortModel(string model)
        {
            if (string.IsNullOrEmpty(model)) return "";
            int slash = model.LastIndexOf('/');
            string tail = slash >= 0 ? model.Substring(slash + 1) : model;
            return tail.Trim();
        }

        private static string FriendlyAgent(string type)
        {
            if (string.IsNullOrEmpty(type)) return "未设置";
            switch (type.ToLowerInvariant())
            {
                case "dsh": return AgentDsh;
                case "codex": return AgentCodex;
                case "claudecode": return AgentClaude;
                case "gemini": return AgentGemini;
                case "opencode": return AgentOpenCode;
                default: return type;
            }
        }

        private static string FriendlyPlatform(string p)
        {
            if (string.IsNullOrEmpty(p)) return p;
            switch (p.ToLowerInvariant())
            {
                case "cloud_web": return "本机频道";
                case "qq": return "QQ";
                case "discord": return "Discord";
                case "feishu": return "飞书";
                case "telegram": return "Telegram";
                case "slack": return "Slack";
                default: return p;
            }
        }

        // 优先从管理 API 读实时状态；失败再从 config.toml 读静态信息
        private List<RoleInfo> FetchRoles()
        {
            string mgmt = ReadManagementToken();
            if (string.IsNullOrEmpty(mgmt)) return null;
            string json = HttpGet("http://127.0.0.1:9820/api/v1/roles", mgmt);
            if (json == null) return null;

            var list = new List<RoleInfo>();
            // 逐个截取角色对象：{"name":"...","display_name":"..." ... "agent_type":"..." ...}
            int pos = 0;
            while (true)
            {
                int nameAt = json.IndexOf("\"name\"", pos, StringComparison.Ordinal);
                if (nameAt < 0) break;

                int objStart = json.LastIndexOf('{', nameAt);
                if (objStart < 0) break;

                int objEnd = FindObjectEnd(json, objStart);
                if (objEnd < 0) break;

                string block = json.Substring(objStart, objEnd - objStart + 1);
                var r = new RoleInfo();
                r.Name = ReadJsonString(block, "name");
                r.AgentType = ReadJsonString(block, "agent_type");
                r.Task = ReadJsonString(block, "current_task");
                r.Model = ReadJsonString(block, "conversation_model");
                r.Online = block.IndexOf("\"online\":true", StringComparison.Ordinal) >= 0;
                if (r.Name.Length > 0 && r.AgentType.Length > 0)
                {
                    r.DisplayName = ChineseNameFromConfig(r.Name);
                    list.Add(r);
                }

                pos = objEnd + 1;
            }
            return list.Count > 0 ? list : null;
        }

        private static int FindObjectEnd(string s, int start)
        {
            int depth = 0;
            bool inString = false;
            for (int i = start; i < s.Length; i++)
            {
                char c = s[i];
                if (inString)
                {
                    if (c == '\\') { i++; continue; }
                    if (c == '"') inString = false;
                    continue;
                }
                if (c == '"') { inString = true; continue; }
                if (c == '{') depth++;
                else if (c == '}')
                {
                    depth--;
                    if (depth == 0) return i;
                }
            }
            return -1;
        }

        private static string ReadJsonString(string block, string key)
        {
            string needle = "\"" + key + "\":\"";
            int at = block.IndexOf(needle, StringComparison.Ordinal);
            if (at < 0) return "";
            int valueStart = at + needle.Length;
            var sb = new StringBuilder();
            for (int i = valueStart; i < block.Length; i++)
            {
                char c = block[i];
                if (c == '\\' && i + 1 < block.Length) { sb.Append(block[i + 1]); i++; continue; }
                if (c == '"') break;
                sb.Append(c);
            }
            return sb.ToString();
        }

        // 频道里显示的名字（小鲸/小码）写在 config.toml 的 ws_url 的 name= 参数里，
        // 管理 API 只返回内部 id，所以这里回配置文件取一次。
        private string ChineseNameFromConfig(string roleId)
        {
            string cfg = FindConfig();
            if (cfg == null) return "";
            string text;
            try { text = File.ReadAllText(cfg); } catch { return ""; }

            string[] blocks = text.Split(new string[] { "[[projects]]" }, StringSplitOptions.None);
            for (int i = 1; i < blocks.Length; i++)
            {
                string body = blocks[i];
                if (ReadTomlString(body, "name") != roleId) continue;

                int wsAt = body.IndexOf("ws_url", StringComparison.Ordinal);
                if (wsAt < 0) return "";
                int lineEnd = body.IndexOf('\n', wsAt);
                string line = lineEnd > 0 ? body.Substring(wsAt, lineEnd - wsAt) : body.Substring(wsAt);

                int nameAt = line.IndexOf("name=", StringComparison.Ordinal);
                if (nameAt < 0) return "";
                int valueStart = nameAt + 5;
                int valueEnd = line.IndexOf('&', valueStart);
                if (valueEnd < 0)
                {
                    int quoteEnd = line.IndexOf('"', valueStart);
                    valueEnd = quoteEnd > 0 ? quoteEnd : line.Length;
                }
                string raw = line.Substring(valueStart, valueEnd - valueStart);
                try { return Uri.UnescapeDataString(raw); }
                catch { return raw; }
            }
            return "";
        }

        // 从 config.toml 的 [management] 段读管理口令
        private string ReadManagementToken()
        {
            if (string.IsNullOrEmpty(_configPath) || !File.Exists(_configPath)) return null;
            try
            {
                bool inMgmt = false;
                foreach (string raw in File.ReadAllLines(_configPath))
                {
                    string s = raw.Trim();
                    if (s.StartsWith("[") && !s.StartsWith("[["))
                    {
                        inMgmt = s == "[management]";
                        continue;
                    }
                    if (!inMgmt) continue;
                    if (!s.StartsWith("token", StringComparison.Ordinal)) continue;
                    int eq = s.IndexOf('=');
                    if (eq < 0) continue;
                    return s.Substring(eq + 1).Trim().Trim('"').Trim('\'');
                }
            }
            catch { }
            return null;
        }

        private static string HttpGet(string url, string token)
        {
            try
            {
                var req = (HttpWebRequest)WebRequest.Create(url);
                req.Timeout = 4000;
                req.Headers.Add("Authorization", "Bearer " + token);
                using (var resp = (HttpWebResponse)req.GetResponse())
                using (var reader = new StreamReader(resp.GetResponseStream(), Encoding.UTF8))
                    return reader.ReadToEnd();
            }
            catch { return null; }
        }

        private List<RoleInfo> ReadFromConfig()
        {
            string cfg = FindConfig();
            if (cfg == null) return null;
            string text;
            try { text = File.ReadAllText(cfg); } catch { return null; }

            var list = new List<RoleInfo>();
            string[] blocks = text.Split(new string[] { "[[projects]]" }, StringSplitOptions.None);
            for (int i = 1; i < blocks.Length; i++)
            {
                string body = blocks[i];
                var r = new RoleInfo();
                r.Name = ReadTomlString(body, "name");
                if (r.Name.Length == 0) r.Name = "(未命名)";

                int agentAt = body.IndexOf("[projects.agent]", StringComparison.Ordinal);
                if (agentAt >= 0)
                {
                    string afterAgent = body.Substring(agentAt);
                    r.AgentType = ReadTomlString(afterAgent, "type");
                }
                int platformCount = CountOccurrences(body, "[[projects.platforms]]");
                for (int k = 0; k < platformCount; k++) r.Platforms.Add("cloud_web");
                list.Add(r);
            }
            return list.Count > 0 ? list : null;
        }

        private static string ReadTomlString(string block, string key)
        {
            // 匹配形如  key = "value"
            string[] lines = block.Split('\n');
            foreach (string raw in lines)
            {
                string line = raw.Trim();
                if (!line.StartsWith(key, StringComparison.Ordinal)) continue;
                int eq = line.IndexOf('=');
                if (eq < 0) continue;
                string value = line.Substring(eq + 1).Trim();
                if (value.StartsWith("\"", StringComparison.Ordinal))
                {
                    int end = value.IndexOf('"', 1);
                    if (end > 0) return value.Substring(1, end - 1);
                }
            }
            return "";
        }

        private static int CountOccurrences(string haystack, string needle)
        {
            int count = 0, at = 0;
            while ((at = haystack.IndexOf(needle, at, StringComparison.Ordinal)) >= 0)
            {
                count++;
                at += needle.Length;
            }
            return count;
        }

        private static GraphicsPath RoundRect(Rectangle r, int radius)
        {
            var path = new GraphicsPath();
            int d = radius * 2;
            if (d <= 0) { path.AddRectangle(r); return path; }
            path.AddArc(r.X, r.Y, d, d, 180, 90);
            path.AddArc(r.Right - d, r.Y, d, d, 270, 90);
            path.AddArc(r.Right - d, r.Bottom - d, d, d, 0, 90);
            path.AddArc(r.X, r.Bottom - d, d, d, 90, 90);
            path.CloseFigure();
            return path;
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing)
                foreach (ToolTip t in _tips) t.Dispose();
            base.Dispose(disposing);
        }
    }
}
