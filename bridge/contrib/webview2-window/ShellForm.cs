// Bothouse Windows window shell: a frameless WinForms + WebView2 window that hosts
// the Bothouse desktop page (/desktop on the local management server). The page has
// its own left sidebar (channel, management panel, device pairing, settings); this
// shell only adds the title bar and native caption buttons at the top-right.
//
// The URL comes from --url or BOTHOUSE_WINDOW_URL (the bothouse tray sets the latter).
// One window per Windows session: a second start hands its URL to the running window,
// brings it to the front and exits.
//
// This file is a self-contained single source file; see README.md for build/run.
// C# 5 syntax only (built with the .NET Framework csc.exe shipped with Windows).

using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.IO.Pipes;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Security.Principal;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using System.Windows.Forms;
using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.WinForms;

namespace BothouseWindowShell
{
    internal static class Program
    {
        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern bool SetDllDirectory(string lpPathName);

        // Only these two managed assemblies may be resolved from the bootstrap cache.
        private static readonly string[] ManagedLibNames = new string[]
        {
            "Microsoft.Web.WebView2.Core",
            "Microsoft.Web.WebView2.WinForms",
        };

        private static string _libDir;

        [STAThread]
        private static void Main()
        {
            string url = StartUrl.Resolve();
            Mutex mutex = null;
            try
            {
                bool createdNew;
                mutex = new Mutex(true, SingleInstance.MutexName(), out createdNew);
                if (!createdNew)
                {
                    // Another window is running in this session: hand it our URL
                    // (the token may have changed) and let it come to the front.
                    SingleInstance.SendToRunning(StartUrl.Explicit());
                    return;
                }

                _libDir = Bootstrap.LibraryDirectory();
                AppDomain.CurrentDomain.AssemblyResolve += ResolveFromLib;
                SetDllDirectory(_libDir);
                TrySetLoaderFolder(_libDir);

                Application.EnableVisualStyles();
                Application.SetCompatibleTextRenderingDefault(false);
                // Created through reflection so the WebView2 assemblies are only
                // loaded after the resolver above is installed.
                Type formType = Type.GetType("BothouseWindowShell.ShellForm", true);
                Application.Run((Form)Activator.CreateInstance(formType, new object[] { url }));
            }
            catch (Exception ex)
            {
                try { File.AppendAllText(Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "fatal.log"), ex.ToString()); } catch { }
            }
            finally
            {
                if (mutex != null)
                {
                    try { mutex.ReleaseMutex(); } catch { }
                    mutex.Dispose();
                }
            }
        }

        private static System.Reflection.Assembly ResolveFromLib(object sender, ResolveEventArgs args)
        {
            try
            {
                string name = new System.Reflection.AssemblyName(args.Name).Name;
                bool allowed = false;
                foreach (string expected in ManagedLibNames)
                    if (string.Equals(name, expected, StringComparison.Ordinal)) { allowed = true; break; }
                if (!allowed) return null;

                string path = Path.Combine(_libDir, name + ".dll");
                if (!File.Exists(path)) return null;
                return System.Reflection.Assembly.Load(File.ReadAllBytes(path));
            }
            catch (Exception ex)
            {
                DebugLog("resolve failed: " + ex.GetType().Name + " hr=" + ex.HResult);
                return null;
            }
        }

        internal static void DebugLog(string message)
        {
            if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("BOTHOUSE_WINDOW_DEBUG"))) return;
            try
            {
                File.AppendAllText(Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "bothouse-window.log"),
                    DateTime.Now.ToString("HH:mm:ss.fff") + " [" + Process.GetCurrentProcess().Id + "] " + message + "\r\n");
            }
            catch { }
        }

        private static void TrySetLoaderFolder(string dir)
        {
            try
            {
                Type env = Type.GetType("Microsoft.Web.WebView2.Core.CoreWebView2Environment, Microsoft.Web.WebView2.Core");
                if (env == null) return;
                System.Reflection.MethodInfo mi = env.GetMethod("SetLoaderDllFolderPath");
                if (mi != null) mi.Invoke(null, new object[] { dir });
            }
            catch { }
        }
    }

    /// <summary>Where the window points: --url, then BOTHOUSE_WINDOW_URL, then the default.</summary>
    internal static class StartUrl
    {
        public const string Default = "http://127.0.0.1:9820/desktop";

        // The URL passed to this process, or null when none was given.
        public static string Explicit()
        {
            string value = GetArgValue("--url");
            if (string.IsNullOrEmpty(value)) value = Environment.GetEnvironmentVariable("BOTHOUSE_WINDOW_URL");
            if (string.IsNullOrEmpty(value)) return null;
            value = value.Trim();
            Uri ignored;
            if (!Origin.TryParse(value, out ignored))
            {
                Program.DebugLog("ignoring invalid start url");
                return null;
            }
            return value;
        }

        public static string Resolve()
        {
            string value = Explicit();
            return string.IsNullOrEmpty(value) ? Default : value;
        }

        private static string GetArgValue(string name)
        {
            string[] args = Environment.GetCommandLineArgs();
            for (int i = 1; i < args.Length; i++)
            {
                string a = args[i];
                if (string.Equals(a, name, StringComparison.OrdinalIgnoreCase))
                    return i + 1 < args.Length ? args[i + 1] : null;
                if (a.StartsWith(name + "=", StringComparison.OrdinalIgnoreCase))
                    return a.Substring(name.Length + 1);
            }
            return null;
        }
    }

    /// <summary>URL helpers. Authorization compares parsed URIs, never display strings.</summary>
    internal static class Origin
    {
        public static bool TryParse(string raw, out Uri uri)
        {
            uri = null;
            Uri candidate;
            if (string.IsNullOrEmpty(raw) || !Uri.TryCreate(raw, UriKind.Absolute, out candidate)) return false;
            if (candidate.Scheme != Uri.UriSchemeHttp && candidate.Scheme != Uri.UriSchemeHttps) return false;
            if (string.IsNullOrEmpty(candidate.Host) || !string.IsNullOrEmpty(candidate.UserInfo)) return false;
            uri = candidate;
            return true;
        }

        public static bool Same(Uri a, Uri b)
        {
            return a != null && b != null
                && string.Equals(a.Scheme, b.Scheme, StringComparison.OrdinalIgnoreCase)
                && string.Equals(a.IdnHost, b.IdnHost, StringComparison.OrdinalIgnoreCase)
                && a.Port == b.Port;
        }

        public static bool IsLoopback(Uri u)
        {
            if (u == null) return false;
            if (u.IsLoopback) return true;
            string h = u.IdnHost.Trim('[', ']');
            return string.Equals(h, "localhost", StringComparison.OrdinalIgnoreCase);
        }

        // Logs only ever show scheme://host:port (the start URL carries a login token).
        public static string Safe(string raw)
        {
            Uri u;
            if (!TryParse(raw, out u)) return "[invalid url]";
            return u.GetLeftPart(UriPartial.Authority);
        }
    }

    /// <summary>
    /// One window per user and Windows session. The first process owns a named mutex and
    /// listens on a named pipe; a later process writes its start URL into the pipe (empty
    /// line = just show the window), allows the owner to take the foreground, and exits.
    /// </summary>
    internal static class SingleInstance
    {
        [DllImport("user32.dll")]
        private static extern bool AllowSetForegroundWindow(int dwProcessId);
        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool GetNamedPipeServerProcessId(IntPtr pipe, out int serverProcessId);

        private const int MaxMessageBytes = 16 * 1024;

        private static string Key()
        {
            string sid = "user";
            try { sid = WindowsIdentity.GetCurrent().User.Value; } catch { }
            int session = 0;
            try { session = Process.GetCurrentProcess().SessionId; } catch { }
            return "BothouseWindow-" + sid + "-" + session;
        }

        public static string MutexName() { return "Local\\" + Key(); }
        private static string PipeName() { return Key(); }

        public static void SendToRunning(string url)
        {
            // The running window may still be starting up; retry for a few seconds.
            for (int attempt = 0; attempt < 10; attempt++)
            {
                try
                {
                    using (NamedPipeClientStream pipe = new NamedPipeClientStream(".", PipeName(), PipeDirection.Out))
                    {
                        pipe.Connect(1000);
                        int pid;
                        if (GetNamedPipeServerProcessId(pipe.SafePipeHandle.DangerousGetHandle(), out pid))
                            AllowSetForegroundWindow(pid);
                        byte[] data = Encoding.UTF8.GetBytes("open\n" + (url ?? "") + "\n");
                        pipe.Write(data, 0, data.Length);
                        pipe.Flush();
                        Program.DebugLog("handed off to running window pid=" + pid + " url=" + Origin.Safe(url));
                        return;
                    }
                }
                catch (Exception ex)
                {
                    Program.DebugLog("hand-off attempt " + attempt + " failed: " + ex.GetType().Name);
                    Thread.Sleep(300);
                }
            }
        }

        // Runs on a background thread for the life of the process; onOpen gets the URL
        // (or null) and is responsible for marshalling to the UI thread.
        public static void Listen(Action<string> onOpen)
        {
            Thread t = new Thread(delegate()
            {
                while (true)
                {
                    try
                    {
                        using (NamedPipeServerStream server = new NamedPipeServerStream(
                            PipeName(), PipeDirection.In, 1, PipeTransmissionMode.Byte, PipeOptions.None))
                        {
                            server.WaitForConnection();
                            byte[] buffer = new byte[MaxMessageBytes];
                            int total = 0, n;
                            while (total < buffer.Length && (n = server.Read(buffer, total, buffer.Length - total)) > 0)
                                total += n;
                            string text = Encoding.UTF8.GetString(buffer, 0, total);
                            string[] lines = text.Split('\n');
                            if (lines.Length < 1 || lines[0].Trim() != "open") continue;
                            string url = lines.Length > 1 ? lines[1].Trim() : "";
                            Uri ignored;
                            if (url.Length > 0 && !Origin.TryParse(url, out ignored)) url = "";
                            onOpen(url.Length == 0 ? null : url);
                        }
                    }
                    catch (Exception ex)
                    {
                        Program.DebugLog("pipe listener error: " + ex.GetType().Name);
                        Thread.Sleep(500);
                    }
                }
            });
            t.IsBackground = true;
            t.Name = "single-instance";
            t.Start();
        }
    }

    /// <summary>
    /// Extracts the embedded WebView2 DLLs (single-file build) or locates the DLLs
    /// copied next to the exe (dev build). Content-addressed directory + SHA256
    /// verification + temp-file-then-rename publication.
    /// </summary>
    internal static class Bootstrap
    {
        private static readonly string[] LibNames = new string[]
        {
            "Microsoft.Web.WebView2.Core.dll",
            "Microsoft.Web.WebView2.WinForms.dll",
            "WebView2Loader.dll",
        };

        public static string LibraryDirectory()
        {
            byte[][] embedded = new byte[LibNames.Length][];
            int present = 0;
            System.Reflection.Assembly asm = System.Reflection.Assembly.GetExecutingAssembly();
            for (int i = 0; i < LibNames.Length; i++)
            {
                using (Stream s = asm.GetManifestResourceStream(LibNames[i]))
                {
                    if (s == null) continue;
                    using (MemoryStream ms = new MemoryStream())
                    {
                        s.CopyTo(ms);
                        embedded[i] = ms.ToArray();
                        present++;
                    }
                }
            }

            string exeDir = AppDomain.CurrentDomain.BaseDirectory;
            if (present == 0)
            {
                // Development build: csc only; the three DLLs must sit next to the exe.
                foreach (string name in LibNames)
                {
                    if (!File.Exists(Path.Combine(exeDir, name)))
                        throw new IOException(
                            "Development build is missing " + name + " next to the exe. " +
                            "Run build.ps1 (which copies the WebView2 DLLs) or use -SingleFile.");
                }
                return exeDir;
            }
            if (present != LibNames.Length)
                throw new IOException("Corrupted build: only " + present + " of " + LibNames.Length +
                                      " WebView2 resources are embedded. Rebuild with build.ps1 -SingleFile.");

            string hash = ContentHash(embedded);
            string leaf = hash.Substring(0, 16);
            string root = TryPrepare(Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
                "bothouse-window", "lib", leaf));
            if (root == null)
                root = TryPrepare(Path.Combine(Path.GetTempPath(), "bothouse-window", "lib", leaf));
            if (root == null)
                root = TryPrepare(Path.Combine(AppDomain.CurrentDomain.BaseDirectory,
                    "bothouse-window-libs", leaf));
            if (root == null)
                throw new IOException(
                    "Cannot create a writable directory for the WebView2 DLLs. " +
                    "Run the exe from a writable folder (for example your user profile) and retry.");

            for (int i = 0; i < LibNames.Length; i++)
                Publish(Path.Combine(root, LibNames[i]), embedded[i], Sha256Hex(embedded[i]));
            return root;
        }

        private static string TryPrepare(string dir)
        {
            try
            {
                Directory.CreateDirectory(dir);
                string probe = Path.Combine(dir, ".write-test");
                File.WriteAllText(probe, "ok");
                File.Delete(probe);
                return dir;
            }
            catch { return null; }
        }

        private static void Publish(string path, byte[] bytes, string expectedHash)
        {
            if (File.Exists(path) && HashMatches(path, expectedHash)) return;

            string temp = path + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try
            {
                File.WriteAllBytes(temp, bytes);
                if (!HashMatches(temp, expectedHash))
                    throw new IOException("Checksum mismatch while writing " + Path.GetFileName(path));

                if (File.Exists(path))
                {
                    try
                    {
                        File.Replace(temp, path, null);
                    }
                    catch (IOException)
                    {
                        // Another process may have published the same content, or the file is locked.
                        if (HashMatches(path, expectedHash)) { TryDelete(temp); return; }
                        throw new IOException(
                            "Cannot update " + Path.GetFileName(path) +
                            " (it is locked by another instance?). Close all bothouse window instances and retry.");
                    }
                }
                else
                {
                    File.Move(temp, path);
                }
            }
            catch
            {
                TryDelete(temp);
                throw;
            }
        }

        private static void TryDelete(string path)
        {
            try { if (File.Exists(path)) File.Delete(path); } catch { }
        }

        private static bool HashMatches(string path, string expectedHash)
        {
            try { return string.Equals(Sha256Hex(File.ReadAllBytes(path)), expectedHash, StringComparison.OrdinalIgnoreCase); }
            catch { return false; }
        }

        private static string ContentHash(byte[][] blobs)
        {
            using (SHA256 sha = SHA256.Create())
            {
                for (int i = 0; i < blobs.Length; i++)
                {
                    byte[] name = Encoding.UTF8.GetBytes(LibNames[i]);
                    sha.TransformBlock(name, 0, name.Length, null, 0);
                    sha.TransformBlock(blobs[i], 0, blobs[i].Length, null, 0);
                }
                sha.TransformFinalBlock(new byte[0], 0, 0);
                return Hex(sha.Hash);
            }
        }

        private static string Sha256Hex(byte[] data)
        {
            using (SHA256 sha = SHA256.Create())
                return Hex(sha.ComputeHash(data));
        }

        private static string Hex(byte[] data)
        {
            StringBuilder sb = new StringBuilder(data.Length * 2);
            foreach (byte b in data) sb.Append(b.ToString("x2"));
            return sb.ToString();
        }
    }

    internal sealed class ShellForm : Form
    {
        // WinForms on .NET Framework reports DeviceDpi as 96 unless app.config opts in, even though
        // app.manifest makes the process PerMonitorV2; on a 250% screen the title bar came out 36 px.
        // Ask Windows directly (GetDpiForWindow / GetDpiForSystem need Windows 10 1607+).
        [DllImport("user32.dll")]
        private static extern uint GetDpiForWindow(IntPtr hwnd);
        [DllImport("user32.dll")]
        private static extern uint GetDpiForSystem();
        [DllImport("dwmapi.dll")]
        private static extern int DwmSetWindowAttribute(IntPtr hwnd, int attr, ref int attrValue, int size);
        [DllImport("user32.dll")]
        private static extern bool ReleaseCapture();
        [DllImport("user32.dll")]
        private static extern IntPtr SendMessage(IntPtr hWnd, int msg, IntPtr wParam, IntPtr lParam);
        [DllImport("user32.dll")]
        private static extern bool SetForegroundWindow(IntPtr hWnd);
        [DllImport("user32.dll")]
        private static extern bool ShowWindow(IntPtr hWnd, int nCmdShow);

        private const int WM_NCLBUTTONDOWN = 0xA1;
        private const int HTCAPTION = 0x2;
        private const int WM_NCHITTEST = 0x0084;
        private const int HTLEFT = 10, HTRIGHT = 11, HTTOP = 12, HTTOPLEFT = 13, HTTOPRIGHT = 14;
        private const int HTBOTTOM = 15, HTBOTTOMLEFT = 16, HTBOTTOMRIGHT = 17;
        private const int SW_RESTORE = 9;

        // Segoe MDL2 Assets glyphs (built into Windows 10/11).
        private const string GlyphMin = "";
        private const string GlyphMax = "";
        private const string GlyphRestore = "";
        private const string GlyphClose = "";

        private enum PagePhase { Idle, Loading, Ready, Failed, InitFailed }

        private readonly Color _chrome;
        private readonly Color _surface;
        private readonly Color _text;
        private readonly Color _secondary;
        private readonly Color _border;
        private readonly Color _accent;
        private readonly Color _hover;
        private static readonly Color CloseHover = Color.FromArgb(196, 43, 28);

        private readonly List<ToolTip> _toolTips = new List<ToolTip>();
        private readonly List<Font> _fonts = new List<Font>();

        private readonly WebView2 _view = new WebView2();
        private readonly Panel _content = new Panel();
        private readonly Panel _errorPanel = new Panel();
        private readonly Label _errorTitle = new Label();
        private readonly Label _errorBody = new Label();
        private readonly Button _btnRetry = new Button();
        private readonly Label _brand = new Label();
        private readonly PictureBox _iconBox = new PictureBox();
        private readonly Button _btnClose = new Button();
        private readonly Button _btnSettings = new Button();
        private readonly Button _btnMin = new Button();
        private readonly Button _btnMax = new Button();
        private readonly Panel _titleBar = new Panel();

        private string _url;
        private Uri _origin;
        private PagePhase _phase = PagePhase.Idle;
        private ulong _navigationId;
        private bool _closing;
        private bool _initializing;
        private bool _viewReady;
        private bool _udfFallback;

        private int _barH, _captionW, _resizeBorder, _iconSize;

        public ShellForm(string url)
        {
            SetUrl(url);

            bool dark = IsDarkTheme();
            _chrome = dark ? Color.FromArgb(32, 34, 38) : Color.FromArgb(244, 245, 247);
            _surface = dark ? Color.FromArgb(24, 26, 30) : Color.White;
            _text = dark ? Color.FromArgb(240, 242, 245) : Color.FromArgb(32, 36, 43);
            _secondary = dark ? Color.FromArgb(168, 176, 189) : Color.FromArgb(96, 104, 116);
            _border = dark ? Color.FromArgb(54, 60, 70) : Color.FromArgb(223, 227, 232);
            _accent = dark ? Color.FromArgb(138, 180, 255) : Color.FromArgb(24, 90, 189);
            _hover = dark ? Color.FromArgb(44, 48, 54) : Color.FromArgb(233, 235, 239);

            ApplyMetrics();

            Text = "Bothouse";
            try
            {
                Icon appIcon = Icon.ExtractAssociatedIcon(Application.ExecutablePath);
                if (appIcon != null) Icon = appIcon;
            }
            catch { }
            FormBorderStyle = FormBorderStyle.None;
            StartPosition = FormStartPosition.CenterScreen;
            SizeToScreen();
            BackColor = _surface;
            DoubleBuffered = true;

            BuildTitleBar();
            BuildContent();
            ApplyTheme();

            Shown += OnShownOnce;
            FormClosing += delegate { _closing = true; };

            Resize += delegate { LayoutAll(); };
            HandleCreated += delegate { ApplyMetrics(); LayoutAll(); };
            DpiChanged += delegate(object s, DpiChangedEventArgs e)
            {
                ApplyMetrics();
                MinimumSize = new Size(Scale(960), Scale(640));
                Bounds = e.SuggestedRectangle;
                LayoutAll();
            };
        }

        private void SetUrl(string url)
        {
            Uri parsed;
            if (!Origin.TryParse(url, out parsed))
            {
                url = StartUrl.Default;
                Origin.TryParse(url, out parsed);
            }
            _url = url;
            _origin = parsed;
        }

        // ---------- metrics / DPI ----------
        private int Dpi()
        {
            try
            {
                uint dpi = IsHandleCreated ? GetDpiForWindow(Handle) : GetDpiForSystem();
                if (dpi >= 96) return (int)dpi;
            }
            catch (EntryPointNotFoundException) { }
            return DeviceDpi;
        }

        private int Scale(int value)
        {
            return (int)Math.Round(value * Dpi() / 96.0);
        }

        // 1320x860 DIP, but never more than 90% of the working area.
        private void SizeToScreen()
        {
            Rectangle area = Screen.PrimaryScreen.WorkingArea;
            int w = Math.Min(Scale(1320), area.Width * 9 / 10);
            int h = Math.Min(Scale(860), area.Height * 9 / 10);
            MinimumSize = new Size(Math.Min(Scale(960), w), Math.Min(Scale(640), h));
            ClientSize = new Size(w, h);
        }

        private void ApplyMetrics()
        {
            _barH = Scale(36);
            _captionW = Scale(46);
            _resizeBorder = Scale(6);
            _iconSize = Scale(16);
        }

        private static bool IsDarkTheme()
        {
            try
            {
                using (Microsoft.Win32.RegistryKey key = Microsoft.Win32.Registry.CurrentUser.OpenSubKey(
                    @"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize"))
                {
                    object v = key == null ? null : key.GetValue("AppsUseLightTheme");
                    if (v is int) return (int)v == 0;
                }
            }
            catch { }
            return false;
        }

        private void ApplyDwm()
        {
            try
            {
                int pref = 2; // DWMWCP_ROUND (Windows 11; ignored on Windows 10)
                DwmSetWindowAttribute(Handle, 33, ref pref, sizeof(int));
                int dark = _surface.GetBrightness() < 0.5f ? 1 : 0;
                DwmSetWindowAttribute(Handle, 20, ref dark, sizeof(int));
            }
            catch { }
        }

        private void ApplyTheme()
        {
            BackColor = _surface;
            _titleBar.BackColor = _chrome;
            _errorPanel.BackColor = _surface;
            _brand.ForeColor = _text;
            _errorTitle.ForeColor = _text;
            _errorBody.ForeColor = _secondary;
            foreach (Button b in new Button[] { _btnClose, _btnMin, _btnMax })
            {
                b.BackColor = _chrome;
                b.ForeColor = _text;
            }
            _btnRetry.BackColor = _accent;
            _btnRetry.ForeColor = _surface.GetBrightness() < 0.5f ? Color.FromArgb(20, 22, 26) : Color.White;
            UpdateMaximizeGlyph();
            Invalidate(true);
        }

        // ---------- title bar ----------
        private void BuildTitleBar()
        {
            _titleBar.Dock = DockStyle.Top;
            _titleBar.BackColor = _chrome;
            _titleBar.Paint += delegate(object s, PaintEventArgs e)
            {
                using (Pen pen = new Pen(_border))
                    e.Graphics.DrawLine(pen, 0, _titleBar.Height - 1, _titleBar.Width, _titleBar.Height - 1);
            };
            _titleBar.MouseDown += DragWindow;

            _iconBox.SizeMode = PictureBoxSizeMode.Zoom;
            _iconBox.BackColor = Color.Transparent;
            try
            {
                if (Icon != null) _iconBox.Image = new Icon(Icon, 32, 32).ToBitmap();
            }
            catch { }
            _iconBox.MouseDown += DragWindow;

            _brand.Text = "Bothouse";
            _brand.Font = TrackFont(new Font("Segoe UI", 10f, FontStyle.Regular));
            _brand.ForeColor = _text;
            _brand.AutoSize = true;
            _brand.BackColor = Color.Transparent;
            _brand.MouseDown += DragWindow;

            // 设置按钮：显示角色 / AI / 常见问题，非技术用户也能看懂
            _btnSettings.Text = "\uE713"; // Segoe MDL2 齿轮
            _btnSettings.Font = TrackFont(new Font("Segoe MDL2 Assets", 10f));
            _btnSettings.FlatStyle = FlatStyle.Flat;
            _btnSettings.FlatAppearance.BorderSize = 0;
            _btnSettings.BackColor = _chrome;
            _btnSettings.ForeColor = _text;
            _btnSettings.TabStop = false;
            _btnSettings.Cursor = Cursors.Hand;
            _btnSettings.AccessibleName = "设置";
            ToolTip settingsTip = new ToolTip();
            settingsTip.SetToolTip(_btnSettings, "设置（角色 / 支持的 AI）");
            _toolTips.Add(settingsTip);
            _btnSettings.MouseEnter += delegate { _btnSettings.BackColor = _hover; };
            _btnSettings.MouseLeave += delegate { _btnSettings.BackColor = _chrome; };
            _btnSettings.Click += delegate { ShowSettings(); };

            MakeCaptionButton(_btnMin, GlyphMin, false, "最小化");
            MakeCaptionButton(_btnMax, GlyphMax, false, "最大化");
            MakeCaptionButton(_btnClose, GlyphClose, true, "关闭");
            _btnMin.Click += delegate { WindowState = FormWindowState.Minimized; };
            _btnMax.Click += delegate { ToggleMaximize(); };
            _btnClose.Click += delegate { Close(); };

            _titleBar.Controls.Add(_iconBox);
            _titleBar.Controls.Add(_brand);
            _titleBar.Controls.Add(_btnSettings);
            _titleBar.Controls.Add(_btnMin);
            _titleBar.Controls.Add(_btnMax);
            _titleBar.Controls.Add(_btnClose);
            Controls.Add(_titleBar);
        }

        private Font TrackFont(Font font)
        {
            _fonts.Add(font);
            return font;
        }

        private void MakeCaptionButton(Button b, string glyph, bool isClose, string tip)
        {
            b.Text = glyph;
            b.Font = TrackFont(new Font("Segoe MDL2 Assets", 10f));
            b.FlatStyle = FlatStyle.Flat;
            b.FlatAppearance.BorderSize = 0;
            b.BackColor = _chrome;
            b.ForeColor = _text;
            b.TabStop = false;
            b.Cursor = Cursors.Hand;
            b.AccessibleName = tip;
            ToolTip tt = new ToolTip();
            tt.SetToolTip(b, tip);
            _toolTips.Add(tt);
            b.MouseEnter += delegate
            {
                b.BackColor = isClose ? CloseHover : _hover;
                b.ForeColor = isClose ? Color.White : _text;
            };
            b.MouseLeave += delegate
            {
                b.BackColor = _chrome;
                b.ForeColor = _text;
            };
        }

        private void UpdateMaximizeGlyph()
        {
            bool maximized = WindowState == FormWindowState.Maximized;
            _btnMax.Text = maximized ? GlyphRestore : GlyphMax;
            _btnMax.AccessibleName = maximized ? "还原" : "最大化";
            _btnMax.Invalidate();
        }

        private void LayoutBars()
        {
            _titleBar.Height = _barH;
            _iconBox.Size = new Size(_iconSize, _iconSize);
            _iconBox.Location = new Point(Scale(12), (_barH - _iconSize) / 2);
            _brand.Location = new Point(Scale(12) + _iconSize + Scale(8), (_barH - _brand.Height) / 2);

            int right = ClientSize.Width;
            _btnClose.Size = new Size(_captionW, _barH);
            _btnMax.Size = new Size(_captionW, _barH);
            _btnMin.Size = new Size(_captionW, _barH);
            _btnClose.Location = new Point(right - _captionW, 0);
            _btnMax.Location = new Point(right - _captionW * 2, 0);
            _btnMin.Location = new Point(right - _captionW * 3, 0);
            _btnSettings.Size = new Size(_captionW, _barH);
            _btnSettings.Location = new Point(right - _captionW * 4, 0);
        }

        protected override void OnResize(EventArgs e)
        {
            base.OnResize(e);
            LayoutAll();
            UpdateMaximizeGlyph();
        }

        private void LayoutAll()
        {
            if (_titleBar.Height == 0) return;
            LayoutBars();
            LayoutErrorPanel();
        }

        protected override void WndProc(ref Message m)
        {
            base.WndProc(ref m);
            if (m.Msg != WM_NCHITTEST || m.Result.ToInt32() != 1) return;
            if (WindowState != FormWindowState.Normal) return;

            Point p = PointToClient(SignedPoint(m.LParam));
            int edge = _resizeBorder;
            bool left = p.X < edge, right = p.X > ClientSize.Width - edge;
            bool top = p.Y < edge, bottom = p.Y > ClientSize.Height - edge;
            if (!left && !right && !top && !bottom) return;

            if (top && left) m.Result = (IntPtr)HTTOPLEFT;
            else if (top && right) m.Result = (IntPtr)HTTOPRIGHT;
            else if (bottom && left) m.Result = (IntPtr)HTBOTTOMLEFT;
            else if (bottom && right) m.Result = (IntPtr)HTBOTTOMRIGHT;
            else if (left) m.Result = (IntPtr)HTLEFT;
            else if (right) m.Result = (IntPtr)HTRIGHT;
            else if (top) m.Result = (IntPtr)HTTOP;
            else m.Result = (IntPtr)HTBOTTOM;
        }

        // Signed 16-bit extraction is required: & 0xFFFF turns -10 into 65526.
        private static Point SignedPoint(IntPtr lParam)
        {
            long bits = lParam.ToInt64();
            return new Point(
                unchecked((short)(bits & 0xFFFF)),
                unchecked((short)((bits >> 16) & 0xFFFF)));
        }

        // ---------- content: webview + error overlay ----------
        private void BuildContent()
        {
            _content.Dock = DockStyle.Fill;
            _content.BackColor = _surface;
            _view.Dock = DockStyle.Fill;
            _view.DefaultBackgroundColor = _surface;
            _content.Controls.Add(_view);

            _errorPanel.Dock = DockStyle.Fill;
            _errorPanel.BackColor = _surface;
            _errorPanel.Visible = false;
            _errorTitle.AutoSize = false;
            _errorTitle.TextAlign = ContentAlignment.MiddleLeft;
            _errorTitle.Font = TrackFont(new Font("Segoe UI", 14f, FontStyle.Bold));
            _errorBody.AutoSize = false;
            _errorBody.TextAlign = ContentAlignment.TopLeft;
            _errorBody.Font = TrackFont(new Font("Segoe UI", 9.5f, FontStyle.Regular));
            _btnRetry.FlatStyle = FlatStyle.Flat;
            _btnRetry.FlatAppearance.BorderSize = 0;
            _btnRetry.Font = TrackFont(new Font("Segoe UI", 9f, FontStyle.Regular));
            _btnRetry.Cursor = Cursors.Hand;
            _btnRetry.Click += delegate { Retry(); };
            _errorPanel.Controls.Add(_errorTitle);
            _errorPanel.Controls.Add(_errorBody);
            _errorPanel.Controls.Add(_btnRetry);
            _content.Controls.Add(_errorPanel);
            Controls.Add(_content);
            _content.BringToFront();
        }

        private void LayoutErrorPanel()
        {
            if (_errorPanel.ClientSize.Width == 0) return;
            int width = Math.Min(Scale(450), _errorPanel.ClientSize.Width - Scale(48));
            int left = (_errorPanel.ClientSize.Width - width) / 2;
            int top = Math.Max(Scale(64), (_errorPanel.ClientSize.Height - Scale(210)) / 2);
            _errorTitle.SetBounds(left, top, width, Scale(34));
            _errorBody.SetBounds(left, top + Scale(42), width, Scale(62));
            _btnRetry.SetBounds(left, top + Scale(116), Scale(112), Scale(34));
        }

        private void UpdateErrorPanel()
        {
            bool failed = _phase == PagePhase.Failed || _phase == PagePhase.InitFailed;
            if (failed)
            {
                bool init = _phase == PagePhase.InitFailed;
                if (init && string.IsNullOrEmpty(_errorTitle.Text)) _errorTitle.Text = "浏览器组件初始化失败";
                if (!init)
                {
                    _errorTitle.Text = "Bothouse 暂时无法打开";
                    _errorBody.Text = "确认 bothouse 已启动（" + Origin.Safe(_url) + "），然后重试。";
                }
                else if (string.IsNullOrEmpty(_errorBody.Text))
                {
                    _errorBody.Text = "WebView2 初始化没有完成。请确认已安装 WebView2 Runtime，然后重试。";
                }
                _btnRetry.Text = init ? "重试初始化" : "重新连接";
                _btnRetry.Enabled = !_initializing;
                _errorPanel.BringToFront();
            }
            _errorPanel.Visible = failed;
            _view.Visible = !failed;
            LayoutErrorPanel();
        }

        // ---------- window behavior ----------
        private void DragWindow(object sender, MouseEventArgs e)
        {
            if (e.Button != MouseButtons.Left) return;
            if (e.Clicks == 2) { ToggleMaximize(); return; }
            ReleaseCapture();
            SendMessage(Handle, WM_NCLBUTTONDOWN, (IntPtr)HTCAPTION, IntPtr.Zero);
        }

        private void ToggleMaximize()
        {
            WindowState = WindowState == FormWindowState.Maximized
                ? FormWindowState.Normal
                : FormWindowState.Maximized;
        }

        // Called (on the UI thread) when a second start of the exe hands over.
        private void OnSecondInstance(string url)
        {
            if (IsClosedOrDisposed()) return;
            Log("second instance: url=" + (url == null ? "(none)" : Origin.Safe(url)));
            if (WindowState == FormWindowState.Minimized) ShowWindow(Handle, SW_RESTORE);
            Show();
            Activate();
            SetForegroundWindow(Handle);
            // Flash TopMost so the window comes up even if the foreground lock refuses.
            TopMost = true;
            TopMost = false;

            if (url != null && !string.Equals(url, _url, StringComparison.Ordinal))
            {
                SetUrl(url);
                if (_viewReady && _view.CoreWebView2 != null)
                {
                    _phase = PagePhase.Loading;
                    _navigationId = 0;
                    UpdateErrorPanel();
                    _view.CoreWebView2.Navigate(_url);
                }
            }
        }

        private void Retry()
        {
            if (IsClosedOrDisposed()) return;
            if (_phase == PagePhase.InitFailed || !_viewReady)
            {
                _errorTitle.Text = "";
                _errorBody.Text = "";
                BeginInitialize();
                return;
            }
            if (_view.CoreWebView2 == null) return;
            Log("retry");
            _phase = PagePhase.Loading;
            _navigationId = 0;
            UpdateErrorPanel();
            _view.CoreWebView2.Navigate(_url);
        }

        private void Reload()
        {
            if (IsClosedOrDisposed()) return;
            if (_phase == PagePhase.Ready && _view.CoreWebView2 != null) _view.CoreWebView2.Reload();
            else Retry();
        }

        // ---------- lifecycle / initialization ----------
        private bool IsClosedOrDisposed()
        {
            return _closing || IsDisposed || Disposing;
        }

        private void OnShownOnce(object sender, EventArgs e)
        {
            Shown -= OnShownOnce;
            ApplyDwm();
            LayoutAll();
            SingleInstance.Listen(delegate(string url)
            {
                try
                {
                    if (!IsClosedOrDisposed())
                        BeginInvoke(new Action(delegate { OnSecondInstance(url); }));
                }
                catch (InvalidOperationException) { }
            });
            BeginInitialize();
        }

        private async void BeginInitialize()
        {
            if (_initializing) return;
            _initializing = true;
            try
            {
                await InitializeViewAsync();
            }
            catch (Exception ex)
            {
                if (IsClosedOrDisposed()) return;
                _phase = PagePhase.InitFailed;
                Log("initialization failed: " + ex.GetType().Name + " hr=" + ex.HResult);
            }
            finally
            {
                _initializing = false;
                if (!IsClosedOrDisposed()) UpdateErrorPanel();
            }
        }

        private async Task InitializeViewAsync()
        {
            _phase = PagePhase.Loading;
            UpdateErrorPanel();

            CoreWebView2Environment env;
            try
            {
                env = await CreateEnvironmentAsync();
            }
            catch (WebView2RuntimeNotFoundException ex)
            {
                if (IsClosedOrDisposed()) return;
                Log("webview2 runtime missing hr=" + ex.HResult);
                ShowRuntimeMissing();
                return;
            }

            if (_udfFallback) Log("using default WebView2 user data folder (custom UDF unavailable)");

            if (IsClosedOrDisposed()) return;
            await _view.EnsureCoreWebView2Async(env);
            if (IsClosedOrDisposed()) return;
            await ConfigureViewAsync(_view.CoreWebView2);
            if (IsClosedOrDisposed()) return;
            _viewReady = true;

            _phase = PagePhase.Loading;
            UpdateErrorPanel();
            _view.CoreWebView2.Navigate(_url);
            Log("navigated " + Origin.Safe(_url));
        }

        private async Task<CoreWebView2Environment> CreateEnvironmentAsync()
        {
            string userDataDir = FindWritableUserDataFolder();
            if (userDataDir != null)
            {
                try
                {
                    CoreWebView2Environment env = await CoreWebView2Environment.CreateAsync(null, userDataDir);
                    Log("user data folder: " + userDataDir);
                    return env;
                }
                catch (Exception ex)
                {
                    // Some Windows 10 machines fail with E_UNEXPECTED for a custom UDF.
                    Log("custom user data folder failed: " + ex.GetType().Name + " hr=" + ex.HResult);
                }
            }
            _udfFallback = true;
            Log("falling back to the default WebView2 user data folder (next to the exe)");
            return await CoreWebView2Environment.CreateAsync();
        }

        // Try LocalAppData, then TEMP, then the exe directory. Returns null when none
        // is writable; WebView2 then uses its default folder next to the exe.
        private string FindWritableUserDataFolder()
        {
            string[] candidates = new string[]
            {
                Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
                    "bothouse-window", "webview2-data"),
                Path.Combine(Path.GetTempPath(), "bothouse-window", "webview2-data"),
                Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "webview2-data"),
            };
            foreach (string dir in candidates)
            {
                try
                {
                    Directory.CreateDirectory(dir);
                    string probe = Path.Combine(dir, ".write-test");
                    File.WriteAllText(probe, "ok");
                    File.Delete(probe);
                    return dir;
                }
                catch (Exception ex)
                {
                    Log("user data candidate rejected: " + dir + " (" + ex.GetType().Name + ")");
                }
            }
            return null;
        }

        private async Task ConfigureViewAsync(CoreWebView2 core)
        {
            core.Settings.AreDefaultContextMenusEnabled = false;
            core.Settings.IsStatusBarEnabled = false;
            core.Settings.IsWebMessageEnabled = true;
            // The page forwards F5 / Ctrl+R itself (see ShortcutScript); browser accelerators
            // stay off so pages can use their own shortcuts.
            core.Settings.AreBrowserAcceleratorKeysEnabled = false;
            core.NewWindowRequested += OnNewWindow;
            core.WebMessageReceived += OnWebMessage;
            core.NavigationStarting += OnNavigationStarting;
            core.FrameNavigationStarting += OnFrameNavigationStarting;
            core.NavigationCompleted += OnNavigationCompleted;
            core.DocumentTitleChanged += delegate { Log("title: " + core.DocumentTitle); };
            await core.AddScriptToExecuteOnDocumentCreatedAsync(ShortcutScript);
        }

        // ---------- links: the window never leaves Bothouse ----------
        private enum LinkAction { Allow, External, Block }

        // Same origin as the start URL, or any loopback page (the sidebar embeds pages
        // served on other local ports), stays in the window. Other http(s)/mailto links
        // open in the system browser; other schemes are blocked except the inert ones.
        private LinkAction Classify(string raw)
        {
            Uri u;
            if (Origin.TryParse(raw, out u))
                return Origin.Same(u, _origin) || Origin.IsLoopback(u) ? LinkAction.Allow : LinkAction.External;
            Uri any;
            if (!Uri.TryCreate(raw, UriKind.Absolute, out any)) return LinkAction.Block;
            string scheme = any.Scheme.ToLowerInvariant();
            if (scheme == "mailto") return LinkAction.External;
            if (scheme == "about" || scheme == "data" || scheme == "blob") return LinkAction.Allow;
            return LinkAction.Block;
        }

        private void OpenExternal(string raw)
        {
            try
            {
                Uri u;
                bool web = Origin.TryParse(raw, out u);
                bool mail = !web && raw.StartsWith("mailto:", StringComparison.OrdinalIgnoreCase);
                if (!web && !mail) return;
                Process.Start(new ProcessStartInfo(web ? u.AbsoluteUri : raw) { UseShellExecute = true });
                Log("opened in system browser: " + (web ? Origin.Safe(raw) : "mailto"));
            }
            catch (Exception ex)
            {
                Log("open external failed: " + ex.GetType().Name);
            }
        }

        private void OnNewWindow(object sender, CoreWebView2NewWindowRequestedEventArgs e)
        {
            // target=_blank / window.open: never a second WebView window.
            e.Handled = true;
            string uri = e.Uri;
            if (Classify(uri) == LinkAction.Block) { Log("new window blocked"); return; }
            OpenExternal(uri);
        }

        private void OnNavigationStarting(object sender, CoreWebView2NavigationStartingEventArgs e)
        {
            LinkAction action = Classify(e.Uri);
            if (action != LinkAction.Allow)
            {
                e.Cancel = true;
                if (action == LinkAction.External) OpenExternal(e.Uri);
                else Log("navigation blocked");
                return;
            }
            _phase = PagePhase.Loading;
            _navigationId = e.NavigationId;
        }

        private void OnFrameNavigationStarting(object sender, CoreWebView2NavigationStartingEventArgs e)
        {
            LinkAction action = Classify(e.Uri);
            if (action == LinkAction.Allow) return;
            e.Cancel = true;
            if (action == LinkAction.External) OpenExternal(e.Uri);
            else Log("frame navigation blocked");
        }

        private void OnNavigationCompleted(object sender, CoreWebView2NavigationCompletedEventArgs e)
        {
            if (_phase != PagePhase.Loading || _navigationId != e.NavigationId) return;
            _phase = e.IsSuccess ? PagePhase.Ready : PagePhase.Failed;
            Log("nav success=" + e.IsSuccess + " status=" + e.WebErrorStatus + " navId=" + e.NavigationId);
            UpdateErrorPanel();
        }

        // Reload must work while the WebView2 has keyboard focus. WebView2 input is handled
        // by the browser process, so the page forwards it through postMessage; the host only
        // accepts messages from the start URL's origin.
        private const string ShortcutScript =
            "(function(){if(window.__bothouseShellKeys)return;window.__bothouseShellKeys=true;" +
            "document.addEventListener('keydown',function(e){" +
            "if(e.defaultPrevented||!window.chrome||!window.chrome.webview)return;" +
            "var r=(e.key==='F5'&&!e.ctrlKey&&!e.altKey&&!e.metaKey)||" +
            "(e.ctrlKey&&!e.shiftKey&&!e.altKey&&!e.metaKey&&(e.key==='r'||e.key==='R'));" +
            "if(r){e.preventDefault();e.stopPropagation();window.chrome.webview.postMessage('shell:reload');}" +
            "},true);})();";

        private void OnWebMessage(object sender, CoreWebView2WebMessageReceivedEventArgs e)
        {
            string message;
            try { message = e.TryGetWebMessageAsString(); }
            catch { return; }
            if (message != "shell:reload") return;

            Uri source;
            if (!Origin.TryParse(e.Source, out source) || !Origin.Same(source, _origin))
            {
                Log("web message rejected: origin mismatch");
                return;
            }
            BeginInvoke(new Action(Reload));
        }

        // ---------- settings (non-technical) ----------
        private void ShowSettings()
        {
            string configPath = ResolveConfigPath();
            using (var dlg = new SettingsDialog(IsDarkTheme(), Math.Max(1, (int)Math.Round(Dpi() / 96.0)), configPath))
                dlg.ShowDialog(this);
        }

        // config.toml 位置：安装版在 %LOCALAPPDATA%\bothouse，便携版在 exe 向上查找
        private static string ResolveConfigPath()
        {
            string fromEnv = Environment.GetEnvironmentVariable("BOTHOUSE_CONFIG");
            if (!string.IsNullOrEmpty(fromEnv) && File.Exists(fromEnv)) return fromEnv;

            string installed = Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
                "bothouse", "config.toml");
            if (File.Exists(installed)) return installed;

            try
            {
                DirectoryInfo dir = new DirectoryInfo(AppDomain.CurrentDomain.BaseDirectory);
                while (dir != null)
                {
                    string c = Path.Combine(dir.FullName, "config.toml");
                    if (File.Exists(c)) return c;
                    dir = dir.Parent;
                }
            }
            catch { }
            return null;
        }

        private void ShowRuntimeMissing()
        {
            _phase = PagePhase.InitFailed;
            _errorTitle.Text = "无法启动浏览器组件";
            _errorBody.Text = "需要 Microsoft Edge WebView2 Runtime。请从微软官网下载安装后重试。";
            UpdateErrorPanel();
            MessageBox.Show(
                "This window needs the Microsoft Edge WebView2 Runtime.\r\n\r\n" +
                "Download it from:\r\nhttps://developer.microsoft.com/microsoft-edge/webview2/\r\n\r\n" +
                "Windows 10/11 usually ships it already.",
                "Bothouse - WebView2 Runtime missing",
                MessageBoxButtons.OK, MessageBoxIcon.Warning);
        }

        internal void Log(string message)
        {
            Program.DebugLog(message);
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing)
            {
                foreach (ToolTip tt in _toolTips) tt.Dispose();
                foreach (Font font in _fonts) font.Dispose();
                if (_iconBox.Image != null) _iconBox.Image.Dispose();
            }
            base.Dispose(disposing);
        }
    }
}
