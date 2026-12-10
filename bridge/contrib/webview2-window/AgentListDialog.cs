using System;
using System.Collections.Generic;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.IO;
using System.Windows.Forms;

namespace BothouseWindowShell
{
    /// <summary>
    /// 「支持的 AI」窗口：列出 bothouse 能接入的全部 17 种 AI 工具，
    /// 标出本机装了哪些、没装的怎么装。给不懂命令行的用户看。
    /// </summary>
    internal sealed class AgentListDialog : Form
    {
        private sealed class AgentEntry
        {
            public string Display;
            public string Id;
            public string Binary;      // 用于检测的 exe 名
            public string Install;     // 安装提示
            public string Note;        // 额外说明
        }

        private static readonly AgentEntry[] Agents = new AgentEntry[]
        {
            new AgentEntry { Display = "DeepSeek Harness (DSH)", Id = "dsh",       Binary = "dsh",      Install = "npm i -g @deepseek-ai/dsh@latest", Note = "模型和 Key 在 DSH 自己的设置里配" },
            new AgentEntry { Display = "OpenAI Codex",          Id = "codex",     Binary = "codex",    Install = "npm i -g @openai/codex", Note = "" },
            new AgentEntry { Display = "Claude Code",           Id = "claudecode",Binary = "claude",   Install = "npm i -g @anthropic-ai/claude-code", Note = "" },
            new AgentEntry { Display = "Google Gemini",         Id = "gemini",    Binary = "gemini",   Install = "npm i -g @google/gemini-cli", Note = "" },
            new AgentEntry { Display = "OpenCode",              Id = "opencode",  Binary = "opencode", Install = "npm i -g opencode-ai", Note = "" },
            new AgentEntry { Display = "Cursor",         Id = "cursor",    Binary = "cursor",   Install = "需安装 Cursor 编辑器", Note = "" },
            new AgentEntry { Display = "Qoder",                 Id = "qoder",     Binary = "qodercli", Install = "需安装 Qoder 命令行版 qodercli", Note = "桌面 App 不算，需要 qodercli 命令" },
            new AgentEntry { Display = "Antigravity",           Id = "antigravity",Binary = "antigravity", Install = "需安装 Antigravity 命令行版", Note = "" },
            new AgentEntry { Display = "Kimi (月之暗面)",        Id = "kimi",      Binary = "kimi",     Install = "需安装 Kimi 命令行版", Note = "" },
            new AgentEntry { Display = "iFlow",                 Id = "iflow",     Binary = "iflow",    Install = "需安装 iFlow 命令行版", Note = "" },
            new AgentEntry { Display = "GitHub Copilot",        Id = "copilot",   Binary = "copilot",  Install = "需安装 GitHub Copilot CLI", Note = "" },
            new AgentEntry { Display = "Devin",                 Id = "devin",     Binary = "devin",    Install = "需安装 Devin 命令行版", Note = "" },
            new AgentEntry { Display = "ACP（通用协议）",        Id = "acp",       Binary = "acp",      Install = "任何支持 ACP 协议的工具", Note = "" },
            new AgentEntry { Display = "pi",                    Id = "pi",        Binary = "pi",       Install = "需安装 pi 命令行版", Note = "" },
            new AgentEntry { Display = "Reasonix",              Id = "reasonix",  Binary = "reasonix", Install = "需安装 Reasonix 命令行版", Note = "" },
            new AgentEntry { Display = "tmux 会话",             Id = "tmux",      Binary = "tmux",     Install = "需安装 tmux（WSL 内）", Note = "" },
            new AgentEntry { Display = "Antigravity（hook 模式）", Id = "antigravityhook", Binary = "antigravity", Install = "同 Antigravity", Note = "" },
        };

        private readonly bool _dark;
        private readonly int _scale;
        private readonly Panel _list;

        private AgentListDialog(bool dark, int scale)
        {
            _dark = dark;
            _scale = scale;

            Text = "支持的 AI · bothouse";
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = false;
            MinimizeBox = false;
            StartPosition = FormStartPosition.CenterParent;
            ClientSize = new Size(S(760), S(620));
            BackColor = dark ? SettingsDialog.BgDarkColor : SettingsDialog.BgLightColor;
            Font = new Font("Microsoft YaHei UI", 9.5f);

            var title = new Label();
            title.Text = "bothouse 支持的 AI（共 " + Agents.Length + " 种）";
            title.Font = new Font("Microsoft YaHei UI", 15f, FontStyle.Bold);
            title.ForeColor = dark ? SettingsDialog.TextDarkColor : SettingsDialog.TextLightColor;
            title.SetBounds(S(24), S(18), S(600), S(32));

            var subtitle = new Label();
            subtitle.Text = "绿色 = 本机已装、可直接用；灰色 = 没装，按提示装完点「重新检测」。";
            subtitle.ForeColor = dark ? SettingsDialog.SubDarkColor : SettingsDialog.SubLightColor;
            subtitle.SetBounds(S(24), S(52), S(700), S(22));

            _list = new Panel();
            _list.SetBounds(S(24), S(82), S(712), S(460));
            _list.AutoScroll = true;
            _list.BackColor = dark ? SettingsDialog.BgDarkColor : SettingsDialog.BgLightColor;

            Button btnRecheck = MakeButton("重新检测", S(24));
            btnRecheck.Click += delegate { LoadAgents(); };

            Button btnFolder = MakeButton("打开安装目录提示", S(132));
            btnFolder.Click += delegate
            {
                MessageBox.Show(this,
                    "本机 AI 工具一般装在：\r\n\r\n" +
                    "  Node 全局包：%APPDATA%\\npm\r\n" +
                    "  Codex：%LOCALAPPDATA%\\OpenAI\\Codex\\bin\r\n" +
                    "  Qoder：D:\\Agent\\Qoder CN\r\n\r\n" +
                    "装完新工具后回到这里点「重新检测」。",
                    "安装位置", MessageBoxButtons.OK, MessageBoxIcon.Information);
            };

            Button btnClose = MakeButton("关闭", S(620));
            btnClose.Click += delegate { Close(); };

            Controls.Add(title);
            Controls.Add(subtitle);
            Controls.Add(_list);
            Controls.Add(btnRecheck);
            Controls.Add(btnFolder);
            Controls.Add(btnClose);

            Shown += delegate { LoadAgents(); };
        }

        public static void Show(Form owner, bool dark, int scale)
        {
            using (var dlg = new AgentListDialog(dark, scale))
                dlg.ShowDialog(owner);
        }

        private int S(int v) { return v * _scale; }

        private Button MakeButton(string text, int left)
        {
            var b = new Button();
            b.Text = text;
            b.FlatStyle = FlatStyle.Flat;
            b.FlatAppearance.BorderSize = 1;
            b.FlatAppearance.BorderColor = _dark ? SettingsDialog.BorderDarkColor : SettingsDialog.BorderLightColor;
            b.BackColor = _dark ? SettingsDialog.CardDarkColor : SettingsDialog.CardLightColor;
            b.ForeColor = _dark ? SettingsDialog.TextDarkColor : SettingsDialog.TextLightColor;
            b.SetBounds(left, S(556), S(100), S(34));
            b.Cursor = Cursors.Hand;
            return b;
        }

        private void LoadAgents()
        {
            _list.Controls.Clear();
            int top = 0;
            foreach (AgentEntry a in Agents)
            {
                bool installed = IsInstalled(a);
                Panel row = BuildRow(a, installed, top);
                _list.Controls.Add(row);
                top += row.Height + S(4);
            }
        }

        private Panel BuildRow(AgentEntry a, bool installed, int top)
        {
            int h = (!installed && !string.IsNullOrEmpty(a.Note)) ? S(68) : S(58);
            var row = new Panel();
            row.SetBounds(0, top, S(692), h);
            row.BackColor = _dark ? SettingsDialog.CardDarkColor : SettingsDialog.CardLightColor;
            row.Paint += delegate(object s, PaintEventArgs e)
            {
                e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
                using (GraphicsPath path = RoundRect(new Rectangle(0, 0, row.Width - 1, row.Height - 1), S(6)))
                using (Pen pen = new Pen(_dark ? SettingsDialog.BorderDarkColor : SettingsDialog.BorderLightColor))
                    e.Graphics.DrawPath(pen, path);
            };

            var dot = new Label();
            dot.Text = "●";
            dot.Font = new Font("Segoe UI", 11f);
            dot.ForeColor = installed ? SettingsDialog.OkGreenColor : SettingsDialog.OffGrayColor;
            dot.SetBounds(S(12), S(10), S(18), S(20));

            var name = new Label();
            name.Text = a.Display;
            name.Font = new Font("Microsoft YaHei UI", 10f, FontStyle.Bold);
            name.ForeColor = _dark ? SettingsDialog.TextDarkColor : SettingsDialog.TextLightColor;
            name.SetBounds(S(34), S(9), S(340), S(22));

            var state = new Label();
            state.Text = installed ? "已安装" : a.Install;
            state.ForeColor = installed ? SettingsDialog.OkGreenColor : (_dark ? SettingsDialog.SubDarkColor : SettingsDialog.SubLightColor);
            state.Font = new Font("Microsoft YaHei UI", 8.5f);
            state.SetBounds(S(34), S(31), S(560), S(18));

            row.Controls.Add(dot);
            row.Controls.Add(name);
            row.Controls.Add(state);

            if (!string.IsNullOrEmpty(a.Note) && !installed)
            {
                var note = new Label();
                note.Text = "※ " + a.Note;
                note.ForeColor = _dark ? Color.FromArgb(200, 170, 90) : Color.FromArgb(150, 110, 30);
                note.Font = new Font("Microsoft YaHei UI", 8f);
                note.SetBounds(S(34), S(48), S(600), S(16));
                row.Controls.Add(note);
            }

            var idLabel = new Label();
            idLabel.Text = a.Id;
            idLabel.Font = new Font("Consolas", 8f);
            idLabel.ForeColor = _dark ? Color.FromArgb(110, 118, 130) : Color.FromArgb(160, 166, 176);
            idLabel.SetBounds(S(624), S(11), S(64), S(18));
            row.Controls.Add(idLabel);

            return row;
        }

        // 检测：PATH + 常见安装目录
        private static bool IsInstalled(AgentEntry a)
        {
            if (string.IsNullOrEmpty(a.Binary)) return false;

            // DSH 桌面版：程序目录存在也算已装（模型/Key 在 DSH 自己设置里配）
            if (a.Id == "dsh")
            {
                string dshNext = @"D:\Agent\DSH NEXT\DSH NEXT.exe";
                if (File.Exists(dshNext)) return true;
                string dshLocal = Path.Combine(
                    Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
                    "Programs", "DSH NEXT", "DSH NEXT.exe");
                if (File.Exists(dshLocal)) return true;
            }

            string[] exts = new string[] { ".exe", ".cmd", ".bat", ".ps1", "" };
            // 1) PATH
            string[] pathDirs = (Environment.GetEnvironmentVariable("PATH") ?? "").Split(';');
            foreach (string dir in pathDirs)
            {
                if (string.IsNullOrEmpty(dir)) continue;
                foreach (string ext in exts)
                {
                    try
                    {
                        if (File.Exists(Path.Combine(dir, a.Binary + ext))) return true;
                    }
                    catch { }
                }
            }

            // 2) 常见目录
            var extra = new List<string>();
            string appData = Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData);
            string localAppData = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
            extra.Add(Path.Combine(appData, "npm"));
            extra.Add(Path.Combine(localAppData, "Programs"));
            extra.Add(Path.Combine(localAppData, "Programs", "bothouse"));
            // DSH 桌面版自带的 CLI
            extra.Add(@"D:\Agent\DSH NEXT");
            extra.Add(@"D:\Agent\DSH NEXT\resources");
            // bothouse 安装目录（随包带了 bothouse.exe）
            extra.Add(AppDomain.CurrentDomain.BaseDirectory);
            extra.Add(Path.Combine(localAppData, "OpenAI", "Codex", "bin"));
            extra.Add(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), ".local", "bin"));
            extra.Add(@"D:\Agent\Qoder CN");

            foreach (string dir in extra)
            {
                if (!Directory.Exists(dir)) continue;
                foreach (string ext in exts)
                {
                    try
                    {
                        if (File.Exists(Path.Combine(dir, a.Binary + ext))) return true;
                    }
                    catch { }
                }
                // 版本子目录（Codex 这类）
                try
                {
                    foreach (string sub in Directory.GetDirectories(dir))
                    {
                        foreach (string ext in exts)
                        {
                            if (File.Exists(Path.Combine(sub, a.Binary + ext))) return true;
                        }
                    }
                }
                catch { }
            }
            return false;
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
    }
}
