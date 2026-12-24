import AppKit
import SwiftUI
import Charts

private struct UsageMetric: Decodable, Identifiable {
    let Name, First, Last, Models, Efforts, Devices, ProjectsText: String
    let Total, Input, Output, Cached, Reason, Write, NonCached, Average, PerSession: Int64
    let Sessions, Turns, Responses, Projects: Int
    let Share, HitRate: Double
    var id: String { Name }
}

private struct QuotaObservation: Decodable, Identifiable {
    let Time, Reset, Window: String
    let Remaining: Double
    var id: String { Time + Reset + Window }
}

private struct UsageSeriesPoint: Decodable, Identifiable {
    let Period, Series: String
    let Value: Int64
    var id: String { Period + "|" + Series }
}

private struct UsageReport: Decodable {
    let Series: [UsageSeriesPoint]?
    let ProjectStats: [String: Int64]?
    let UnknownShare: Double
    let History: [QuotaObservation]?
    let Error, Account, Status, Updated, Coverage, Note: String
    let Accounts: [String]
    let Devices, Projects, Models, Efforts, Sources: [String]?
    let Roots, Peers: [String: String]?
    let Files, Changed, Bad, Skipped, Unknown, Partial, Conflicts, Gaps: Int
    let Legacy: Int64
    let Summary: UsageMetric
    let Ranking, Trend: [UsageMetric]?
}

private struct UsageQuery: Encodable, Equatable {
    var Account = "", Device = "", Project = "", Model = "", Effort = "", Source = "", Thread = ""
    var Group = "项目", Grain = "每日", Sort = "总量", Split = "总量"
    var Ascending = false, Sync = false, Refresh = false
    var Directory = "", Secret = "", Name = UserDefaults.standard.string(forKey: "usageDeviceName") ?? ""
    var Aliases = UserDefaults.standard.dictionary(forKey: "usageAliases") as? [String: String] ?? [:]
    var Limit = 10
    var Start = "", End = ""
}

private let usageCalendar: Calendar = {
    var calendar = Calendar(identifier: .gregorian)
    calendar.timeZone = TimeZone(identifier: "Asia/Shanghai")!
    calendar.firstWeekday = 2
    return calendar
}()

private func usageDay(_ date: Date) -> String {
    let parts = usageCalendar.dateComponents([.year, .month, .day], from: date)
    return String(format: "%04d-%02d-%02d", parts.year!, parts.month!, parts.day!)
}

private func compactUsage(_ n: Int64) -> String {
    guard n >= 0 else { return "--" }
    for (scale, suffix) in [(1_000_000_000, "B"), (1_000_000, "M"), (1_000, "K")] where n >= scale {
        return String(format: "%.2f", Double(n) / Double(scale)) + suffix
    }
    return String(n)
}

// 串行请求复用窗口内的只读数据集，关窗后关闭管道让辅助进程退出。
private actor UsageWorker {
    private var process: Process?
    private let input = Pipe()
    private let output = Pipe()

    func load(_ query: UsageQuery) throws -> UsageReport {
        if process == nil {
            let task = Process()
            task.executableURL = URL(fileURLWithPath: CommandLine.arguments[0]).deletingLastPathComponent().appendingPathComponent("QuotaUsage")
            task.standardInput = input
            task.standardOutput = output
            try task.run()
            process = task
        }
        var request = try JSONEncoder().encode(query)
        request.append(10)
        guard process?.isRunning == true else { throw CocoaError(.executableLoad) }
        try input.fileHandleForWriting.write(contentsOf: request)
        var data = Data()
        while data.last != 10 {
            let part = output.fileHandleForReading.availableData
            guard !part.isEmpty else { throw CocoaError(.fileReadCorruptFile) }
            data.append(part)
        }
        return try JSONDecoder().decode(UsageReport.self, from: data)
    }

    deinit { try? input.fileHandleForWriting.close() }
}

private struct UsageDashboard: View {
    @State private var query = UsageQuery()
    @State private var report: UsageReport?
    @State private var range = "近 7 天"
    @State private var from = Date()
    @State private var until = Date()
    @State private var showOptions = false
    @State private var showHistory = false
    @State private var pending = false
    @State private var failure = ""
    @State private var revision = 0
    @State private var worker = UsageWorker()
    @State private var root = ""
    @State private var mappingError = ""
    @State private var alias = ""
    @State private var hovered: String?
    private let groups = ["项目", "模型", "推理强度", "模型 × 强度", "会话", "任务来源", "设备"]
    private let periods = ["今日", "昨日", "近 7 天", "本周", "上周", "近 30 天", "本月", "上月", "自定义"]

    private func dates() -> (Date, Date) {
        let calendar = usageCalendar
        let now = Date()
        func days(_ offset: Int, _ date: Date = Date()) -> Date {
            calendar.date(byAdding: .day, value: offset, to: date)!
        }
        let monday = calendar.dateInterval(of: .weekOfYear, for: now)!.start
        let first = calendar.dateInterval(of: .month, for: now)!.start
        switch range {
        case "今日": return (now, now)
        case "昨日": return (days(-1), days(-1))
        case "本周": return (monday, now)
        case "上周": return (days(-7, monday), days(-1, monday))
        case "近 30 天": return (days(-29), now)
        case "本月": return (first, now)
        case "上月": return (calendar.date(byAdding: .month, value: -1, to: first)!, days(-1, first))
        case "自定义": return (from, until)
        default: return (days(-6), now)
        }
    }

    private var request: UsageQuery {
        var value = query
        let (a, b) = dates()
        value.Start = usageDay(a)
        value.End = usageDay(b)
        return value
    }

    private func picker(_ title: String, _ selection: Binding<String>, _ items: [String]?) -> some View {
        Picker(title, selection: selection) {
            Text(title).tag("")
            ForEach(items ?? [], id: \.self) { Text($0).tag($0) }
        }.labelsHidden().frame(maxWidth: 180)
    }

    private var filters: some View {
        VStack {
            HStack {
                Picker("日期", selection: $range) {
                    ForEach(periods, id: \.self) { Text($0) }
                }.labelsHidden().frame(width: 115)
                if range == "自定义" {
                    DatePicker("从", selection: $from, displayedComponents: .date)
                    DatePicker("到", selection: $until, displayedComponents: .date)
                }
                picker("选择账号", $query.Account, report?.Accounts)
                Spacer()
                if pending { ProgressView().controlSize(.small) }
                Button("额度历史") { showHistory = true }
                Button("同步与设置") { showOptions = true }
                Button("刷新") { revision += 1 }.disabled(pending)
            }
            HStack {
                picker("全部设备", $query.Device, report?.Devices)
                picker("全部项目", $query.Project, report?.Projects)
                picker("全部模型", $query.Model, report?.Models)
                picker("全部强度", $query.Effort, report?.Efforts)
                picker("全部来源", $query.Source, report?.Sources)
                Button("重置") {
                    query.Device = ""; query.Model = ""; query.Project = ""; query.Effort = ""
                    query.Source = ""; query.Thread = ""; query.Group = "项目"; range = "近 7 天"
                }
            }
        }
    }

    private func cards(_ m: UsageMetric) -> some View {
        let items = [("总 Token", m.Total), ("输入", m.Input), ("输出", m.Output), ("推理", m.Reason), ("缓存输入", m.Cached)]
        return VStack(alignment: .leading, spacing: 10) {
            HStack {
                ForEach(items, id: \.0) { item in
                    VStack(alignment: .leading) {
                        Text(item.0).foregroundStyle(.secondary)
                        Text(compactUsage(item.1)).font(.title2.bold()).monospacedDigit()
                            .help(item.1 < 0 ? "未知" : item.1.formatted())
                    }.padding(12).frame(maxWidth: .infinity, alignment: .leading)
                        .background(.quaternary, in: RoundedRectangle(cornerRadius: 10))
                }
            }
            let rate = m.HitRate < 0 ? "--" : String(format: "%.1f%%", m.HitRate)
            Text("缓存命中率 \(rate)　非缓存输入 \(compactUsage(m.NonCached))　缓存写入 \(compactUsage(m.Write))　会话 \(m.Sessions)　回合 \(m.Turns)　响应 \(m.Responses)　活跃项目 \(m.Projects)")
            Text("平均每回合 \(compactUsage(m.Average))　平均每会话 \(compactUsage(m.PerSession))").foregroundStyle(.secondary)
        }
    }

    private func trend(_ points: [UsageMetric]) -> some View {
        VStack(alignment: .leading) {
            HStack {
                Text("用量趋势").font(.headline)
                if let p = points.first(where: { $0.Name == hovered }) {
                    Text("\(p.Name)　\(p.Total.formatted()) Token").monospacedDigit()
                }
                Spacer()
                Picker("分组", selection: $query.Split) {
                    ForEach(["总量", "设备", "输入与输出", "模型", "任务来源"], id: \.self) { Text($0) }
                }.labelsHidden().frame(width: 130)
                Picker("粒度", selection: $query.Grain) {
                    ForEach(["每小时", "每日", "每周", "每月"], id: \.self) { Text($0) }
                }.labelsHidden().frame(width: 100)
            }
            Chart(report?.Series ?? []) { p in
                BarMark(x: .value("时间", p.Period), y: .value("Token", p.Value))
                    .foregroundStyle(by: .value("分组", p.Series))
            }.chartLegend(query.Split == "总量" ? .hidden : .visible)
            .chartXSelection(value: $hovered).frame(height: 150)
        }
    }

    private func ranking(_ rows: [UsageMetric]) -> some View {
        VStack(alignment: .leading) {
            HStack {
                if !query.Thread.isEmpty {
                    Button("‹ 会话列表") { query.Thread = ""; query.Group = "会话" }
                    Text(query.Thread)
                } else {
                    Picker("排行", selection: $query.Group) {
                        ForEach(groups, id: \.self) { Text($0) }
                    }.pickerStyle(.segmented).labelsHidden()
                }
                if query.Group == "会话" {
                    Picker("条数", selection: $query.Limit) {
                        ForEach([10, 20, 50, 0], id: \.self) { n in Text(n == 0 ? "全部" : "Top \(n)").tag(n) }
                    }.frame(width: 120)
                }
                Picker("排序", selection: $query.Sort) {
                    ForEach(["总量", "输入", "输出", "推理", "回合", "会话", "每回合"], id: \.self) { Text($0) }
                }.frame(width: 130)
                Button(query.Ascending ? "↑" : "↓") { query.Ascending.toggle() }
            }
            Table(rows) {
                TableColumn(query.Group) { r in
                    if query.Group == "项目" || query.Group == "会话" {
                        Button(r.Name) {
                            if query.Group == "项目" { query.Project = r.Name; query.Group = "会话" }
                            else { query.Thread = r.Name; query.Group = "回合" }
                        }.buttonStyle(.link)
                    } else { Text(r.Name) }
                }.width(min: 140)
                TableColumn("总量") { Text(compactUsage($0.Total)).help($0.Total.formatted()) }.width(80)
                TableColumn("占比") { Text(String(format: "%.1f%%", $0.Share)) }.width(55)
                TableColumn("输入 / 输出") { Text("\(compactUsage($0.Input)) / \(compactUsage($0.Output))").help("\($0.Input) / \($0.Output)") }.width(145)
                TableColumn("推理") { Text(compactUsage($0.Reason)).help(String($0.Reason)) }.width(75)
                TableColumn("会话 / 回合") { Text("\($0.Sessions) / \($0.Turns)") }.width(82)
                TableColumn("每回合") { Text(compactUsage($0.Average)) }.width(76)
                TableColumn("最近使用", value: \.Last).width(135)
                TableColumn("首次使用", value: \.First).width(135)
                TableColumn("项目 · 设备 · 模型 · 强度") { r in
                    let value = [r.ProjectsText, r.Devices, r.Models, r.Efforts].joined(separator: " · ")
                    Text(value).help(value)
                }.width(min: 300)
            }.frame(minHeight: 170)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            filters
            if !failure.isEmpty { Text(failure).foregroundStyle(.red) }
            if let report {
                cards(report.Summary)
                if report.Summary.Responses == 0 {
                    Text(report.Note).foregroundStyle(.secondary)
                } else { trend(report.Trend ?? []) }
                ranking(report.Ranking ?? [])
                Text("\(report.Status)　北京时间 · \(report.Updated)　覆盖 \(report.Coverage)　异常文件 \(report.Bad)　待核对回合 \(report.Gaps)")
                    .font(.caption).foregroundStyle(.secondary)
            } else { Spacer() }
        }
        .padding(18).frame(minWidth: 950, minHeight: 730)
        .background(Color(nsColor: .windowBackgroundColor))
        .environment(\.timeZone, usageCalendar.timeZone)
        .task(id: query.Sync) {
            while query.Sync && !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(900)) } catch { return }
                if !pending { await update(true) }
            }
        }
        .onChange(of: query.Account) { _, _ in
            query.Sync = false; query.Secret = ""; query.Thread = ""; query.Group = "项目"
            query.Project = ""; query.Device = ""; query.Model = ""; query.Source = ""; query.Effort = ""
        }
        .sheet(isPresented: $showOptions) { settings }
        .sheet(isPresented: $showHistory) {
            VStack(alignment: .leading, spacing: 12) {
                Text("订阅剩余额度 · 本机观测").font(.headline)
                Text("仅按账号、日期和趋势粒度筛选。每个重置窗口保留区间内最后读数。")
                if (report?.History ?? []).isEmpty { Text("没有对应的本机额度观测") }
                Table(report?.History ?? []) {
                    TableColumn("观测时间", value: \.Time)
                    TableColumn("额度窗口", value: \.Window)
                    TableColumn("剩余") { Text(String(format: "%.1f%%", $0.Remaining)) }
                    TableColumn("重置时间", value: \.Reset)
                }
                Button("关闭") { showHistory = false }.keyboardShortcut(.defaultAction)
            }.padding(20).frame(width: 700, height: 480)
        }
        .task(id: request) { await update(false) }
        .onChange(of: revision) { _, _ in Task { await update(true) } }
    }

    @MainActor private func update(_ refresh: Bool) async {
        var value = request
        guard value.Start <= value.End else { pending = false; report = nil; failure = "起始日期晚于结束日期"; return }
        pending = true
        do {
            try await Task.sleep(for: .milliseconds(180))
            value.Refresh = refresh
            let result = try await worker.load(value)
            guard !Task.isCancelled else { return }
            value.Refresh = false
            if value == request {
                report = result
                failure = result.Error
                if query.Account.isEmpty { query.Account = result.Account }
            }
        } catch is CancellationError { return }
        catch { failure = "无法读取用量，请关闭窗口后重试。" }
        pending = false
    }

    private var settings: some View {
        Form {
            if let r = report {
                Text("未知来源占比 " + (r.Summary.Total > 0 ? String(format: "%.1f%%", r.UnknownShare) : "--"))
                Text("日志 \(r.Files)　更新 \(r.Changed)　异常 \(r.Bad)　未完成 \(r.Partial)　跳过 \(r.Skipped)")
                Text("归属不明记录 \(r.Unknown)　冲突 \(r.Conflicts)　全期历史推断 \(r.Legacy.formatted()) Token（另列）")
                ForEach((r.Peers ?? [:]).keys.sorted(), id: \.self) { key in Text("\(key)　\(r.Peers?[key] ?? "")") }
            }
            TextField("本机名称", text: $query.Name)
            Text("项目归属 · 本机所选日期，按 Token 统计").font(.headline)
            if let stats = report?.ProjectStats {
                Text(stats.keys.sorted().map { "\($0) \((stats[$0] ?? 0).formatted())" }.joined(separator: "　"))
                    .fixedSize(horizontal: false, vertical: true)
            }
            Text("相同别名可合并项目。清空别名可撤销。进入会话后可单独指定会话或回合。").font(.caption)
            if !mappingError.isEmpty { Text(mappingError).foregroundStyle(.red) }
            Picker("项目映射", selection: $root) {
                Text("选择本机项目").tag("")
                ForEach((report?.Roots ?? [:]).keys.sorted(), id: \.self) { key in Text(report?.Roots?[key] ?? "").tag(key) }
            }.onChange(of: root) { _, key in alias = query.Aliases[key] ?? "" }
            HStack {
                TextField("两端使用相同别名", text: $alias)
                Button("应用映射") {
                    do {
                        let name = alias.trimmingCharacters(in: .whitespacesAndNewlines)
                        var rules = query.Aliases
                        rules[root] = name.isEmpty ? nil : name
                        let folder = URL.applicationSupportDirectory.appending(path: "Codex Quota/Usage")
                        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
                        try JSONEncoder().encode(rules).write(to: folder.appending(path: "aliases.json"), options: .atomic)
                        UserDefaults.standard.set(rules, forKey: "usageAliases")
                        query.Aliases = rules
                        mappingError = ""
                    } catch { mappingError = "项目映射保存失败，原设置已保留。" }
                }.disabled(root.isEmpty || report?.Roots?[root] == nil)
            }
            Divider()
            Text("此处仅控制窗口同步，独立定时任务不受影响。请在两端选择同一坚果云工具目录，并妥善保管配对码。")
            Button(query.Directory.isEmpty ? "选择同步目录…" : query.Directory) {
                let panel = NSOpenPanel()
                panel.canChooseDirectories = true; panel.canChooseFiles = false
                if panel.runModal() == .OK { query.Directory = panel.url?.path ?? "" }
            }.disabled(query.Sync)
            HStack {
                SecureField("64 位十六进制配对码", text: $query.Secret)
                Button("生成并复制") {
                    query.Secret = (0..<32).map { _ in String(format: "%02x", UInt8.random(in: 0...255)) }.joined()
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(query.Secret, forType: .string)
                }
            }.disabled(query.Sync)
            Toggle("启用脱敏同步", isOn: $query.Sync)
                .disabled(!query.Sync && (query.Directory.isEmpty || query.Secret.count != 64 || query.Account.isEmpty || query.Account == "归属不明"))
            Button("完成") { UserDefaults.standard.set(query.Name, forKey: "usageDeviceName"); showOptions = false }.keyboardShortcut(.defaultAction)
        }.padding(24).frame(width: 580)
    }
}

final class UsageWindow: NSObject, NSWindowDelegate {
    private var window: NSWindow?
    func show() {
        if window == nil {
            let panel = NSWindow(contentViewController: NSHostingController(rootView: UsageDashboard()))
            panel.title = "Codex Quota · 用量分析"
            panel.styleMask = [.titled, .closable, .resizable, .miniaturizable]
            panel.setContentSize(NSSize(width: 1160, height: 800))
            panel.center()
            panel.delegate = self
            panel.isReleasedWhenClosed = false
            window = panel
        }
        NSApp.activate()
        window?.makeKeyAndOrderFront(nil)
    }

    func windowWillClose(_ notification: Notification) { window = nil }
}
