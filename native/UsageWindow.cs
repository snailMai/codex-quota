using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;
using System.Windows.Forms.DataVisualization.Charting;
using Map = System.Collections.Generic.Dictionary<string, object>;

internal sealed class UsageWindow : Form
{
    readonly JavaScriptSerializer json = new JavaScriptSerializer { MaxJsonLength = 64 * 1024 * 1024 };
    readonly FlowLayoutPanel filters = new FlowLayoutPanel { Dock = DockStyle.Top, AutoSize = true };
    readonly FlowLayoutPanel options = new FlowLayoutPanel { Dock = DockStyle.Top, AutoSize = true, Visible = false };
    readonly Label summary = new Label { Dock = DockStyle.Top, Height = 98, Padding = new Padding(8) };
    readonly Label status = new Label { Dock = DockStyle.Bottom, Height = 52, Padding = new Padding(6) };
    readonly DataGridView table = new DataGridView { Dock = DockStyle.Fill, ReadOnly = true,
        AllowUserToAddRows = false, RowHeadersVisible = false, AutoSizeColumnsMode = DataGridViewAutoSizeColumnsMode.DisplayedCells };
    readonly Chart chart = new Chart { Dock = DockStyle.Top, Height = 180 };
    readonly Dictionary<string, ComboBox> choices = new Dictionary<string, ComboBox>();
    readonly DateTimePicker start = new DateTimePicker { Width = 125, Format = DateTimePickerFormat.Short };
    readonly DateTimePicker end = new DateTimePicker { Width = 125, Format = DateTimePickerFormat.Short };
    readonly System.Windows.Forms.Timer syncTimer = new System.Windows.Forms.Timer { Interval = 15 * 60 * 1000 };
    readonly System.Windows.Forms.Timer debounce = new System.Windows.Forms.Timer { Interval = 220 };
    readonly TextBox secret = new TextBox { Width = 160, UseSystemPasswordChar = true };
    readonly TextBox deviceName = new TextBox { Width = 110 };
    readonly Label projectStats = new Label { AutoSize = true };
    readonly TextBox alias = new TextBox { Width = 120 };
    readonly ComboBox roots = new ComboBox { Width = 300, DropDownWidth = 500, DropDownStyle = ComboBoxStyle.DropDownList };
    readonly CheckBox sync = new CheckBox { Text = "启用本次同步", AutoSize = true };
    readonly Dictionary<string, string> aliases = new Dictionary<string, string>();
    readonly string config = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
        "Codex Quota", "Usage", "aliases.json");
    readonly Dictionary<string, string> rootIds = new Dictionary<string, string>();
    string directory = "", thread = "", setHistory, auditText = "", activeCutoff = "";
    readonly TextBox cutoff = new TextBox { Width = 190 };
    bool applying, refreshing = true, busy, queued, ascending;
    Process worker;
    System.Collections.IEnumerable history;

    readonly CheckBox snapshot = new CheckBox { Text = "使用最近双端快照", AutoSize = true, Checked = true };
    readonly DataGridView projects = new DataGridView { Dock = DockStyle.Fill, ReadOnly = true,
        RowHeadersVisible = false, AllowUserToAddRows = false, AutoSizeColumnsMode = DataGridViewAutoSizeColumnsMode.Fill };
    Map[] catalog = new Map[0];
    Map edit;

    string ProjectNumber(object value)
    {
        long n = Convert.ToInt64(value);
        string unit = choices["Unit"].Text;
        if (unit == "亿" || (unit == "自动" && n >= 100000000)) return (n / 1e8).ToString("F2") + " 亿";
        if (unit == "万" || (unit == "自动" && n >= 10000)) return (n / 1e4).ToString("F2") + " 万";
        return n.ToString("N0");
    }

    void ProjectRow(Map row, string name, string rank, string percent)
    {
        string[] fields = { "Mac", "Windows", "Unassigned", "Total" };
        int i = projects.Rows.Add(rank, name, ProjectNumber(row["Mac"]), ProjectNumber(row["Windows"]),
            ProjectNumber(row["Unassigned"]), ProjectNumber(row["Total"]), percent);
        for (int j = 0; j < fields.Length; j++)
            projects.Rows[i].Cells[j+2].ToolTipText = Convert.ToInt64(row[fields[j]]).ToString("N0");
        if (rank == "") projects.Rows[i].DefaultCellStyle.ForeColor = Color.SteelBlue;
    }

    void ProjectTable(Map r, Map summaryRow)
    {
        catalog = ((System.Collections.IEnumerable)r["Catalog"] ?? new object[0]).Cast<Map>().ToArray();
        bool show = choices["Group"].Text == "项目排行";
        projects.Visible = show;
        table.Visible = chart.Visible = !show;
        if (!show) return;
        double total = Convert.ToDouble(summaryRow["Total"]);
        double coverage = total > 0 ? 100 * Convert.ToDouble(r["Assigned"]) / total : 0;
        summary.Text += String.Format("    已归属 {0}    覆盖率 {1:F2}%", ProjectNumber(r["Assigned"]), coverage);
        projects.Rows.Clear();
        int index = 0;
        foreach (Map row in (System.Collections.IEnumerable)r["Ranking"] ?? new object[0])
            ProjectRow(row, (string)row["Name"], (++index).ToString(), Convert.ToDouble(row["Share"]).ToString("F2")+"%");
        foreach (Map row in (System.Collections.IEnumerable)r["ProjectBuckets"] ?? new object[0])
            ProjectRow(row, (string)row["Name"], "", Convert.ToDouble(row["Share"]).ToString("F2")+"%");
        ProjectRow(summaryRow,"总计","",total > 0 ? "100%" : "0%");
    }

    void ManageProjects()
    {
        if (busy || catalog.Length == 0) { MessageBox.Show("等待首次同步完成后刷新，再管理项目。"); return; }
        var items = catalog;
        using (var view = new Form { Text="项目管理", Width=800, Height=520, StartPosition=FormStartPosition.CenterParent }) {
            var list = new ListBox { Dock=DockStyle.Fill, HorizontalScrollbar=true };
            var actions = new FlowLayoutPanel { Dock=DockStyle.Bottom, AutoSize=true };
            var target = new ComboBox { Width=310, DropDownStyle=ComboBoxStyle.DropDownList };
            var name = new TextBox { Width=210 };
            foreach (var item in items) {
                var id = (string)item["ID"];
                var text = item["OS"]+" · "+item["Name"]+" · "+id.Substring(0,6)+"/"+id.Substring(27,6);
                list.Items.Add(text+"    "+item["Method"]+" → "+item["Display"]+
                    ((bool)item["Pending"] ? "  同名待确认" : "")+((bool)item["Merged"] ? "  已合并" : "")+
                    ((bool)item["Hidden"] ? "  仅本机" : ""));
                target.Items.Add(text);
            }
            list.SelectedIndexChanged += delegate { target.SelectedIndex=-1; name.Clear(); };
            Action<string> apply = delegate(string action) {
                if (list.SelectedIndex < 0) return;
                var item = items[list.SelectedIndex];
                if (action == "merge" && (target.SelectedIndex < 0 || Equals(items[target.SelectedIndex]["Group"],item["Group"]))) {
                    MessageBox.Show("请选择不同项目作为合并目标。"); return;
                }
                if (action=="split" && !(bool)item["Merged"]) { MessageBox.Show("该项目尚未合并。"); return; }
                if (action!="merge" && action!="split" && !(bool)item["Local"]) { MessageBox.Show("请在来源设备修改名称与同步权限。"); return; }
                edit = new Map { {"ID",item["ID"]},{"Action",action},{"Name",name.Text},
                    {"Target",target.SelectedIndex<0 ? "" : items[target.SelectedIndex]["ID"]} };
                view.Close();
            };
            actions.Controls.Add(new Label { Text="先选择来源项目，再选择合并目标。名称仅由来源设备设置，清空可恢复。规则在下次同步传递。", AutoSize=true });
            actions.SetFlowBreak(actions.Controls[0],true);
            actions.Controls.Add(target);
            AddButton(actions,"确认合并",delegate { apply("merge"); });
            AddButton(actions,"拆出所选项目",delegate { apply("split"); });
            actions.SetFlowBreak(actions.Controls[actions.Controls.Count-1],true);
            actions.Controls.Add(name);
            AddButton(actions,"保存简称",delegate { apply("name"); });
            AddButton(actions,"停止名称同步",delegate { apply("hide"); });
            AddButton(actions,"恢复名称同步",delegate { apply("show"); });
            view.Controls.Add(list); view.Controls.Add(actions);
            view.ShowDialog(this);
            if (edit != null) { choices["Project"].SelectedIndex=0; Schedule(); }
        }
    }


    [STAThread]
    static void Main()
    {
        bool created;
        using (var mutex = new Mutex(true, @"Local\CodexQuotaAnalysis", out created)) {
            if (!created) return;
            Application.EnableVisualStyles();
            Application.Run(new UsageWindow());
        }
    }

    void AddChoice(string key, params string[] values)
    {
        var box = new ComboBox { Width = 135, DropDownStyle = ComboBoxStyle.DropDownList };
        box.Items.AddRange(values);
        box.SelectedIndex = 0;
        choices[key] = box;
        box.SelectedIndexChanged += delegate {
            if (applying) return;
            if (key == "Mode") {
                bool turn = thread != "";
                applying = true;
                if (turn) choices["Group"].SelectedIndex = 0;
                thread = "";
                applying = false;
            }
            if (key == "Account") {
                setHistory = null;
                cutoff.Clear();
                sync.Checked = false;
                secret.Clear();
                ResetFilters();
            }
            if (key == "Group") thread = "";
            Schedule();
        };
        filters.Controls.Add(box);
    }

    static void AddButton(Control target, string name, Action action)
    {
        var button = new Button { Text = name, AutoSize = true };
        button.Click += delegate { action(); };
        target.Controls.Add(button);
    }

    void ResetFilters()
    {
        applying = true;
        foreach (string key in new[] { "Device", "Project", "Model", "Effort", "Source", "Group" })
            choices[key].SelectedIndex = 0;
        thread = "";
        applying = false;
        Schedule();
    }

    public UsageWindow()
    {
        Text = "Codex Quota · 用量分析";
        Size = new Size(1220, 850);
        MinimumSize = new Size(900, 720);
        AutoScaleMode = AutoScaleMode.Dpi;
        Font = SystemFonts.MessageBoxFont;
        Padding = new Padding(12);
        AddChoice("Range", "近 7 天", "今日", "昨日", "本周", "上周", "近 30 天", "本月", "上月", "全部", "自定义");
        filters.Controls.AddRange(new Control[] { start, end });
        start.ValueChanged += delegate { Schedule(); };
        end.ValueChanged += delegate { Schedule(); };
        AddChoice("Account", "选择账号");
        AddChoice("Mode", "严格统计", "综合统计");
        AddChoice("Device", "全部设备");
        AddChoice("Project", "全部项目");
        AddChoice("Model", "全部模型");
        AddChoice("Effort", "全部强度");
        AddChoice("Source", "全部来源");
        AddChoice("Group", "项目排行", "项目", "模型", "推理强度", "模型 × 强度", "会话", "任务来源", "设备");
        AddChoice("Split", "总量", "设备", "输入与输出", "模型", "任务来源");
        AddChoice("Grain", "每日", "每小时", "每周", "每月");
        AddChoice("Limit", "Top 10", "Top 20", "Top 50", "全部");
        AddChoice("Unit","自动","Token","万","亿");
        AddChoice("Sort", "总量", "Mac", "Windows", "设备待确认", "名称", "输入", "输出", "推理", "回合", "会话", "每回合");
        AddButton(filters, "切换明暗", ToggleTheme);
        AddButton(filters, "反向排序", delegate { ascending = !ascending; Schedule(); });
        AddButton(filters, "重置", ResetFilters);
        AddButton(filters, "刷新", delegate { refreshing = true; Schedule(); });
        AddButton(filters, "额度历史", ShowHistory);
        AddButton(filters, "项目管理", ManageProjects);
        options.Controls.Add(snapshot);
        options.Controls.Add(new Label { AutoSize = true, Text = "恢复截止点（北京时间 yyyy-MM-dd HH:mm:ss.SSS）" });
        options.Controls.Add(cutoff);
        AddButton(options, "确认单账号并启用恢复", delegate {
            if (busy || choices["Account"].SelectedIndex < 1 || choices["Account"].Text == "归属不明" || cutoff.Text.Trim() == "") return;
            if (MessageBox.Show("确认所有历史均属当前账号？两端截止点须一致。现有同步会发布独立脱敏恢复分片。", "历史恢复", MessageBoxButtons.OKCancel) != DialogResult.OK) return;
            setHistory = cutoff.Text.Trim(); Schedule();
        });
        AddButton(options, "停用本机恢复", delegate { setHistory = ""; Schedule(); });
        AddButton(options, "响应集合校验", delegate {
            using (var dialog = new Form { Width = 720, Height = 480, Text = "响应集合与异常标识" }) {
                dialog.Controls.Add(new TextBox { Multiline = true, Dock = DockStyle.Fill, ReadOnly = true, ScrollBars = ScrollBars.Vertical, Text = auditText });
                dialog.ShowDialog(this);
            }
        });
        snapshot.CheckedChanged += delegate { syncTimer.Enabled = sync.Checked || snapshot.Checked; Schedule(); };
        AddButton(filters, "同步与设置", delegate { options.Visible = !options.Visible; });
        deviceName.Leave += delegate { Schedule(); };
        if (File.Exists(config)) {
            try { aliases = json.Deserialize<Dictionary<string,string>>(File.ReadAllText(config)) ?? aliases; }
            catch (Exception) { MessageBox.Show("无法读取本地项目别名。"); }
        }
        options.Controls.Add(new Label { Text = "本机名称", AutoSize = true });
        options.Controls.Add(deviceName);
        options.Controls.Add(projectStats);
        options.Controls.Add(new Label { Text = "项目映射（同名合并，留空撤销，进入会话可逐回合设置）", AutoSize = true });
        options.Controls.Add(roots);
        options.Controls.Add(alias);
        roots.SelectedIndexChanged += delegate {
            string value;
            if (rootIds.ContainsKey(roots.Text)) alias.Text = aliases.TryGetValue(rootIds[roots.Text], out value) ? value : "";
        };
        AddButton(options, "应用别名", delegate {
            if (!rootIds.ContainsKey(roots.Text)) return;
            var next = new Dictionary<string, string>(aliases);
            string key = rootIds[roots.Text];
            if (String.IsNullOrWhiteSpace(alias.Text)) next.Remove(key);
            else next[key] = alias.Text.Trim();
            try {
                Directory.CreateDirectory(Path.GetDirectoryName(config));
                string temp = config + ".tmp";
                File.WriteAllText(temp, json.Serialize(next));
                if (File.Exists(config)) File.Replace(temp, config, null);
                else File.Move(temp, config);
                aliases.Clear();
                foreach (var item in next) aliases.Add(item.Key, item.Value);
            } catch (IOException) { MessageBox.Show("无法保存别名。"); }
            catch (UnauthorizedAccessException) { MessageBox.Show("没有保存别名的权限。"); }
            Schedule();
        });
        AddButton(options, "选择同步目录", delegate {
            if (sync.Checked) return;
            using (var dialog = new FolderBrowserDialog()) {
                if (dialog.ShowDialog() == DialogResult.OK) directory = dialog.SelectedPath;
            }
        });
        options.Controls.Add(secret);
        AddButton(options, "生成并复制配对码", delegate {
            if (sync.Checked) return;
            var bytes = new byte[32];
            using (var rng = System.Security.Cryptography.RandomNumberGenerator.Create()) rng.GetBytes(bytes);
            secret.Text = BitConverter.ToString(bytes).Replace("-", "").ToLowerInvariant();
            Clipboard.SetText(secret.Text);
        });
        options.Controls.Add(sync);
        sync.CheckedChanged += delegate {
            if (sync.Checked && (directory == "" || secret.Text.Length != 64 ||
                choices["Account"].SelectedIndex < 1 || choices["Account"].Text == "归属不明")) {
                sync.Checked = false;
                MessageBox.Show("请选择已确认账号、同步目录并输入 64 位配对码。");
                return;
            }
            secret.Enabled = !sync.Checked;
            syncTimer.Enabled = sync.Checked || snapshot.Checked;
            Schedule();
        };
        chart.ChartAreas.Add("Usage");
        chart.Legends.Add("分组");
        foreach (string col in new[] { "名称", "总 Token", "占比", "输入", "输出", "推理", "会话", "回合", "每回合",
            "最近使用", "首次使用", "项目", "设备", "模型", "推理强度" }) table.Columns.Add(col, col);
        table.CellDoubleClick += delegate(object sender, DataGridViewCellEventArgs e) {
            if (e.RowIndex < 0) return;
            string name = (string)table.Rows[e.RowIndex].Cells[0].Value;
            if (choices["Group"].Text == "项目") {
                choices["Project"].SelectedItem = name;
                choices["Group"].SelectedItem = "会话";
            } else if (choices["Group"].Text == "会话") {
                thread = thread == "" ? name : "";
                Schedule();
            }
        };
        foreach (string col in new[] { "排名", "项目", "Mac", "Windows", "设备待确认", "合计", "占比" }) {
            int i = projects.Columns.Add(col,col);
            projects.Columns[i].SortMode = DataGridViewColumnSortMode.Programmatic;
            projects.Columns[i].FillWeight = i == 0 ? 45 : i == 1 ? 185 : 100;
            if (i > 1) projects.Columns[i].DefaultCellStyle.Alignment = DataGridViewContentAlignment.MiddleRight;
        }
        projects.ColumnHeaderMouseClick += delegate(object sender, DataGridViewCellMouseEventArgs e) {
            if (e.ColumnIndex < 0) return;
            string field = new[] { "总量","名称","Mac","Windows","设备待确认","总量","总量" }[e.ColumnIndex];
            ascending = choices["Sort"].Text == field ? !ascending : field=="名称";
            choices["Sort"].SelectedItem = field;
            Schedule();
        };
        projects.CellDoubleClick += delegate(object sender, DataGridViewCellEventArgs e) {
            if (e.RowIndex < 0 || e.RowIndex >= projects.Rows.Count-1) return;
            choices["Project"].SelectedItem = projects.Rows[e.RowIndex].Cells[1].Value;
            choices["Sort"].SelectedIndex = 0;
            choices["Group"].SelectedItem = "会话";
        };
        Controls.AddRange(new Control[] { projects, table, chart, summary, options, filters, status });
        syncTimer.Tick += delegate { if (sync.Checked) refreshing = true; Schedule(); };
        syncTimer.Enabled = snapshot.Checked;
        debounce.Tick += delegate { debounce.Stop(); Request(); };
        Shown += delegate { Schedule(); };
        FormClosed += delegate {
            syncTimer.Dispose();
            debounce.Dispose();
            if (worker != null) {
                if (!worker.HasExited) worker.StandardInput.Close();
                worker.Dispose();
            }
        };
    }

    void ToggleTheme()
    {
        bool dark = BackColor != Color.FromArgb(29, 34, 40);
        Color background = dark ? Color.FromArgb(29, 34, 40) : SystemColors.Control;
        Color surface = dark ? Color.FromArgb(43, 50, 59) : SystemColors.Window;
        Color ink = dark ? Color.WhiteSmoke : SystemColors.ControlText;
        BackColor = background;
        ForeColor = ink;
        foreach (Control item in filters.Controls.Cast<Control>().Concat(options.Controls.Cast<Control>())) {
            item.BackColor = surface;
            item.ForeColor = ink;
            Button button = item as Button;
            if (button != null) button.FlatStyle = FlatStyle.Flat;
        }
        projects.BackgroundColor = surface; projects.DefaultCellStyle.BackColor = surface; projects.DefaultCellStyle.ForeColor = ink;
        table.BackgroundColor = surface;
        table.DefaultCellStyle.BackColor = surface;
        table.DefaultCellStyle.ForeColor = ink;
        table.EnableHeadersVisualStyles = false;
        table.ColumnHeadersDefaultCellStyle.BackColor = background;
        table.ColumnHeadersDefaultCellStyle.ForeColor = ink;
        chart.BackColor = chart.ChartAreas[0].BackColor = background;
        foreach (Axis axis in chart.ChartAreas[0].Axes) {
            axis.LabelStyle.ForeColor = ink;
            axis.LineColor = ink;
            axis.MajorGrid.LineColor = dark ? Color.DimGray : Color.Gainsboro;
        }
    }

    void Schedule()
    {
        if (applying) return;
        start.Visible = end.Visible = choices["Range"].Text == "自定义";
        debounce.Stop();
        debounce.Start();
    }

    Map Query()
    {
        DateTime now = DateTime.UtcNow.AddHours(8).Date;
        DateTime monday = now.AddDays(-((int)now.DayOfWeek + 6) % 7);
        DateTime month = new DateTime(now.Year, now.Month, 1);
        DateTime a = now.AddDays(-6), b = now;
        switch (choices["Range"].Text) {
            case "今日": a = now; break;
            case "昨日": a = b = now.AddDays(-1); break;
            case "本周": a = monday; break;
            case "上周": a = monday.AddDays(-7); b = monday.AddDays(-1); break;
            case "近 30 天": a = now.AddDays(-29); break;
            case "本月": a = month; break;
            case "上月": a = month.AddMonths(-1); b = month.AddDays(-1); break;
            case "全部": a = new DateTime(1970,1,1); break;
            case "自定义": a = start.Value.Date; b = end.Value.Date; break;
        }
        var q = new Map();
        foreach (string key in new[] { "Device", "Account", "Project", "Model", "Effort", "Source" })
            q[key] = choices[key].SelectedIndex > 0 ? choices[key].Text : "";
        q["Start"] = a.ToString("yyyy-MM-dd", System.Globalization.CultureInfo.InvariantCulture);
        q["End"] = b.ToString("yyyy-MM-dd", System.Globalization.CultureInfo.InvariantCulture);
        q["Thread"] = thread;
        q["Group"] = thread == "" ? choices["Group"].Text : "回合";
        q["Split"] = choices["Split"].Text;
        q["Grain"] = choices["Grain"].Text;
        q["Sort"] = choices["Sort"].Text;
        q["Ascending"] = ascending;
        q["Limit"] = new[] { 10, 20, 50, 0 }[choices["Limit"].SelectedIndex];
        q["Refresh"] = refreshing;
        refreshing = false;
        q["Sync"] = sync.Checked;
        q["Secret"] = secret.Text;
        q["Directory"] = directory;
        q["Name"] = deviceName.Text;
        q["Aliases"] = aliases;
        q["UseSynced"] = snapshot.Checked;
        q["Comprehensive"] = choices["Mode"].SelectedIndex == 1;
        if (setHistory != null) { q["SetHistory"] = setHistory; setHistory = null; }
        if (edit != null) { q["Edit"] = edit; edit = null; }
        return q;
    }

    void Request()
    {
        if (busy) { queued = true; return; }
        busy = true;
        string line = json.Serialize(Query());
        status.Text = "正在读取本机用量…";
        ThreadPool.QueueUserWorkItem(delegate {
            Map result = null;
            try {
                if (worker == null || worker.HasExited) {
                    worker = Process.Start(new ProcessStartInfo(Path.Combine(Application.StartupPath, "quota-usage.exe")) {
                        UseShellExecute = false, CreateNoWindow = true, RedirectStandardInput = true,
                        RedirectStandardOutput = true, StandardOutputEncoding = new UTF8Encoding(false)
                    });
                }
                byte[] bytes = Encoding.UTF8.GetBytes(line + "\n");
                worker.StandardInput.BaseStream.Write(bytes, 0, bytes.Length);
                worker.StandardInput.BaseStream.Flush();
                result = json.Deserialize<Map>(worker.StandardOutput.ReadLine());
            } catch (Exception) { result = null; }
            if (IsDisposed || !IsHandleCreated) return;
            try {
                BeginInvoke(new Action(delegate {
                    busy = false;
                    if (queued) { queued = false; Request(); return; }
                    if (result == null) status.Text = "用量读取失败，请检查分析程序。";
                    else ShowReport(result);
                }));
            } catch (InvalidOperationException) { }
        });
    }

    static string Number(object value)
    {
        long n = Convert.ToInt64(value);
        if (n < 0) return "--";
        if (n >= 1000000000) return (n / 1e9).ToString("F2") + "B";
        if (n >= 1000000) return (n / 1e6).ToString("F2") + "M";
        if (n >= 1000) return (n / 1e3).ToString("F2") + "K";
        return n.ToString();
    }

    void ShowHistory()
    {
        using (var view = new Form { Text = "订阅剩余额度 · 本机观测 · 仅按账号、日期与粒度筛选", Width = 750, Height = 480 }) {
            var grid = new DataGridView { Dock = DockStyle.Fill, ReadOnly = true, RowHeadersVisible = false,
                AllowUserToAddRows = false, AutoSizeColumnsMode = DataGridViewAutoSizeColumnsMode.Fill };
            foreach (string name in new[] { "观测时间", "额度窗口", "剩余", "重置时间" }) grid.Columns.Add(name, name);
            foreach (Map point in history ?? new object[0])
                grid.Rows.Add(point["Time"], point["Window"], Convert.ToDouble(point["Remaining"]).ToString("F1") + "%", point["Reset"]);
            view.Controls.Add(grid);
            view.ShowDialog(this);
        }
    }

    void ShowReport(Map r)
    {
        if ((string)r["Error"] != "") { status.Text = (string)r["Error"]; return; }
        applying = true;
        bool unavailable = false;
        foreach (string key in new[] { "Device", "Account", "Project", "Model", "Effort", "Source" }) {
            var box = choices[key];
            string value = key == "Account" ? (string)r["Account"] : box.Text;
            while (box.Items.Count > 1) box.Items.RemoveAt(box.Items.Count - 1);
            foreach (object item in (System.Collections.IEnumerable)r[key + "s"] ?? new object[0]) box.Items.Add(item);
            if (key != "Account" && !box.Items.Contains(value)) unavailable = true;
            box.SelectedIndex = Math.Max(0, box.Items.IndexOf(value));
        }
        object stats;
        projectStats.Text = r.TryGetValue("ProjectStats", out stats) && stats is Map
            ? "所选日期本机原始 Token  " + String.Join("  ", ((Map)stats).Select(x => x.Key + " " + Number(x.Value)))
            : "";
        string oldRoot = roots.Text;
        roots.Items.Clear();
        rootIds.Clear();
        foreach (var pair in (Map)r["Roots"]) {
            rootIds[(string)pair.Value] = pair.Key;
            roots.Items.Add(pair.Value);
        }
        roots.SelectedItem = oldRoot;
        applying = false;
        if (unavailable) { Schedule(); return; }
        history = (System.Collections.IEnumerable)r["History"];
        if (cutoff.Text == activeCutoff || cutoff.Text == "") cutoff.Text = (string)r["HistoryUntil"];
        activeCutoff = (string)r["HistoryUntil"];
        var issues = ((System.Collections.IEnumerable)r["Anomalies"] ?? new object[0]).Cast<string>().ToArray();
        auditText = "恢复截止点 " + activeCutoff + "\r\n当前筛选响应集合 SHA-256\r\n" + r["ResponseDigest"] +
            "\r\n全期异常及暂缓标识 " + issues.Length + "\r\n" + String.Join("\r\n", issues);
        Map m = (Map)r["Summary"];
        double rate = Convert.ToDouble(m["HitRate"]);
        summary.Text = String.Format("总 Token {0:N0}    输入 {1}    输出 {2}    推理 {3}    缓存输入 {4}    命中率 {5}\n会话 {6}    回合 {7}    响应 {8}    项目 {9}    每回合 {10}    每会话 {11}    非缓存输入 {12}    缓存写入 {13}",
            m["Total"], Number(m["Input"]), Number(m["Output"]), Number(m["Reason"]), Number(m["Cached"]),
            rate < 0 ? "--" : rate.ToString("F1") + "%", m["Sessions"], m["Turns"], m["Responses"], m["Projects"],
            Number(m["Average"]), Number(m["PerSession"]), Number(m["NonCached"]), Number(m["Write"]));
        summary.Text += String.Format("\n{0}    严格恢复 {1:N0}    历史估算 {2:N0}    Windows 待验收 {3:N0}    异常标识 {4}",
            r["HistoryStatus"], r["Recovered"], r["Estimated"], r["Pending"], issues.Length);
        ProjectTable(r,m);
        chart.Series.Clear();
        var points = ((System.Collections.IEnumerable)r["Series"] ?? new object[0]).Cast<Map>().ToList();
        var periods = points.Select(x => (string)x["Period"]).Distinct().ToList();
        foreach (var group in points.GroupBy(x => (string)x["Series"])) {
            var series = chart.Series.Add("series" + chart.Series.Count);
            series.LegendText = group.Key;
            series.ChartType = SeriesChartType.StackedColumn;
            series.ToolTip = "#AXISLABEL · " + group.Key + " · #VALY{N0} Token";
            var values = group.ToDictionary(x => (string)x["Period"], x => Convert.ToDouble(x["Value"]));
            foreach (string period in periods)
                series.Points.AddXY(period, values.ContainsKey(period) ? values[period] : 0);
        }
        table.Rows.Clear();
        foreach (Map row in (System.Collections.IEnumerable)r["Ranking"] ?? new object[0]) {
            int index = table.Rows.Add(row["Name"], Number(row["Total"]), Convert.ToDouble(row["Share"]).ToString("F1")+"%",
                Number(row["Input"]), Number(row["Output"]), Number(row["Reason"]), row["Sessions"], row["Turns"],
                Number(row["Average"]), row["Last"], row["First"], row["ProjectsText"], row["Devices"], row["Models"], row["Efforts"]);
            table.Rows[index].Cells[1].ToolTipText = row["Total"].ToString();
        }
        string peers = r["Peers"] == null ? "" : String.Join("  ", ((Map)r["Peers"]).Select(x => x.Key + " " + x.Value));
        status.Text = String.Format("{0}  {1}  北京时间 {2}  覆盖 {3}  {4}\n异常文件 {5}  跳过 {6}  待核对回合 {7}  归属不明 {8}  全期历史推断 {9}  双击项目或会话下钻",
            r["Status"], peers, r["Updated"], r["Coverage"], r["Note"],
            r["Bad"], r["Skipped"], r["Gaps"], r["Unknown"], r["Legacy"]);
        if (Convert.ToInt64(m["Total"]) > 0)
            status.Text += "  未知来源 " + Convert.ToDouble(r["UnknownShare"]).ToString("F1") + "%";
    }
}
