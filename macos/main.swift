import AppKit
import ApplicationServices
import CoreText
import OSLog

private final class QuotaRingView: NSView {
    private var quota = Quota()
    private var centers: (fiveHours: CGFloat, weekly: CGFloat) = (0, 0)

    func update(quota: Quota, fiveHoursX: CGFloat, weeklyX: CGFloat) {
        guard self.quota != quota || centers != (fiveHoursX, weeklyX) else { return }
        self.quota = quota
        centers = (fiveHoursX, weeklyX)
        needsDisplay = true
    }

    override func draw(_ dirtyRect: NSRect) {
        super.draw(dirtyRect)
        guard let context = NSGraphicsContext.current?.cgContext else { return }
        context.setLineWidth(1.15)
        context.setLineCap(.round)
        drawRing(at: centers.fiveHours, remaining: quota.fiveHours, in: context)
        drawRing(at: centers.weekly, remaining: quota.weekly, in: context)
    }

    private func drawRing(at x: CGFloat, remaining: Int?, in context: CGContext) {
        let radius: CGFloat = 4
        let y = bounds.midY
        let ring = CGRect(x: x - radius, y: y - radius, width: 2 * radius, height: 2 * radius)
        context.setStrokeColor(NSColor.quaternaryLabelColor.cgColor)
        context.strokeEllipse(in: ring)
        guard let remaining, remaining > 0 else { return }
        context.setStrokeColor(NSColor.systemGreen.cgColor)
        if remaining >= 100 {
            context.strokeEllipse(in: ring)
        } else {
            let start = CGFloat.pi / 2
            let end = start - 2 * .pi * CGFloat(remaining) / 100
            context.addArc(center: CGPoint(x: x, y: y), radius: radius, startAngle: start,
                           endAngle: end, clockwise: true)
            context.strokePath()
        }
    }
}

final class QuotaApplication: NSObject, NSApplicationDelegate {
    private struct MenuBar {
        let item: NSStatusItem
        let status: NSMenuItem
        let lastRead: NSMenuItem
        let accessibility: NSMenuItem
        let screenCapture: NSMenuItem
        let calibration: NSMenuItem
    }

    private let codexIdentifier = "com.openai.codex"
    private let log = Logger(subsystem: "com.snailmai.codex-quota", category: "desktop")
    private let worker = DispatchQueue(label: "com.snailmai.codex-quota.reader", qos: .utility)
    private let reader = DesktopReader()
    private let size = CGSize(width: 286, height: 22)
    private let sessionReader = SessionQuotaReader()
    private var panel: NSPanel?
    private var label: NSTextField?
    private var rings: QuotaRingView?
    private var menuBar: MenuBar?
    private var displayOptions = DisplayOptions()
    private var displaySettingsOpen = false
    private var timer: Timer?
    private var lastQuotaRead = -Double.infinity
    private var visiblePID: pid_t?
    private var inFlight = false
    private var quota = Quota()
    private var sessionQuota = SessionQuota()
    private var sessionPID: pid_t?
    private var nextSessionRead: TimeInterval = 0
    private var sessionReadInFlight = false
    private var popupReading: (quota: Quota, date: Date, pid: pid_t)?
    private var popupInFlight = false
    private var popupWatch = PopupWatch()
    private var nextPopupRead: TimeInterval = 0
    private var footerInFlight = false
    private var nextFooterRead: TimeInterval = 0
    private var nextWindowFallback: TimeInterval = 0
    private var placementWindow: CodexWindow?
    private var placementGeneration = 0
    private var visualFrame: CGRect?
    private var footerProbe: FooterProbe?
    private var accessibilityPlacement = AccessibilityPlacement()
    private var accessibilityTrusted = false
    private var calibratedFrame: CGRect?
    private var calibration: CalibratedFooter?
    private var calibrationPending = false
    private let calibrationKey = "calibratedModelFooter"
    private var captureState = ""
    private var footerState = ""
    private var accessibilityFooterState = ""
    private var currentStatus = ""
    private var currentPlacement = ""
    private var resetDisplay = ""
    private var permissionState: String?
    private var renderedLine: (first: String, second: String, size: CGSize)?

    func applicationDidFinishLaunching(_ notification: Notification) {
        if NSRunningApplication.runningApplications(withBundleIdentifier: "com.snailmai.codex-quota")
            .contains(where: { $0.processIdentifier != ProcessInfo.processInfo.processIdentifier }) {
            NSApp.terminate(nil)
            return
        }
        if let data = UserDefaults.standard.data(forKey: calibrationKey) {
            calibration = try? JSONDecoder().decode(CalibratedFooter.self, from: data)
        }
        NSWorkspace.shared.notificationCenter.addObserver(
            self, selector: #selector(frontmostChanged), name: NSWorkspace.didActivateApplicationNotification,
            object: nil)
        applyDisplayOptions()
        if !displayOptions.hasVisibleSurface {
            DispatchQueue.main.async { [weak self] in self?.showDisplaySettings() }
        }
    }

    private var usageProcess: Process?

    @objc private func showUsage() {
        if let task = usageProcess, task.isRunning {
            NSRunningApplication(processIdentifier: task.processIdentifier)?.activate()
            return
        }
        let task = Process()
        task.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/QuotaAnalysis")
        do {
            try task.run()
            usageProcess = task
        } catch {
            let alert = NSAlert()
            alert.messageText = "无法打开用量分析，请检查应用包是否完整。"
            alert.runModal()
        }
    }

    private func makeMenuBar() -> MenuBar {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        item.button?.font = .monospacedDigitSystemFont(ofSize: 11, weight: .medium)
        item.button?.setAccessibilityLabel("Codex Quota")
        let status = NSMenuItem(title: "", action: nil, keyEquivalent: "")
        let lastRead = NSMenuItem(title: "", action: nil, keyEquivalent: "")
        let accessibility = NSMenuItem(title: "启用辅助功能…", action: #selector(requestPermission), keyEquivalent: "")
        let screenCapture = NSMenuItem(title: "启用屏幕读取…", action: #selector(requestScreenPermission), keyEquivalent: "")
        let calibration = NSMenuItem(title: "定位模型按钮左侧…", action: #selector(beginCalibration), keyEquivalent: "")
        let settings = NSMenuItem(title: "显示设置…", action: #selector(showDisplaySettings), keyEquivalent: "")
        let quit = NSMenuItem(title: "退出 Codex Quota", action: #selector(quitApp), keyEquivalent: "q")
        let menu = NSMenu()
        menu.addItem(status)
        menu.addItem(lastRead)
        let usage = NSMenuItem(title: "用量分析…", action: #selector(showUsage), keyEquivalent: "u")
        for action in [usage, settings, accessibility, screenCapture, calibration] {
            action.target = self
            menu.addItem(action)
        }
        menu.addItem(.separator())
        quit.target = self
        menu.addItem(quit)
        item.menu = menu
        return MenuBar(item: item, status: status, lastRead: lastRead,
                       accessibility: accessibility, screenCapture: screenCapture, calibration: calibration)
    }

    private func applyDisplayOptions() {
        if displayOptions.menuBar, menuBar == nil {
            menuBar = makeMenuBar()
        } else if !displayOptions.menuBar, let menuBar {
            NSStatusBar.system.removeStatusItem(menuBar.item)
            self.menuBar = nil
        }
        menuBar?.calibration.isHidden = !displayOptions.inlineOverlay
        if !displayOptions.inlineOverlay {
            panel?.orderOut(nil)
            panel = nil
            label = nil
            rings = nil
            renderedLine = nil
            currentPlacement = ""
            accessibilityPlacement = AccessibilityPlacement()
            calibratedFrame = nil
            clearVisualFooter()
        }
        guard displayOptions.hasVisibleSurface else {
            timer?.invalidate()
            timer = nil
            sessionPID = nil
            reset()
            return
        }
        if timer == nil {
            timer = Timer.scheduledTimer(withTimeInterval: 0.65, repeats: true) { [weak self] _ in self?.tick() }
        }
        tick()
    }

    @objc private func showDisplaySettings() {
        guard !displaySettingsOpen else { return }
        displaySettingsOpen = true
        defer { displaySettingsOpen = false }

        let menuBar = NSButton(checkboxWithTitle: "在 macOS 菜单栏显示额度", target: nil, action: nil)
        menuBar.state = displayOptions.menuBar ? .on : .off
        let inline = NSButton(checkboxWithTitle: "在 ChatGPT 输入框旁显示额度", target: nil, action: nil)
        inline.state = displayOptions.inlineOverlay ? .on : .off
        let fields = NSStackView(views: [menuBar, inline])
        fields.orientation = .vertical
        fields.alignment = .leading
        fields.spacing = 8
        fields.frame = CGRect(origin: .zero, size: fields.fittingSize)

        let alert = NSAlert()
        alert.messageText = "显示设置"
        alert.informativeText = "关闭菜单栏后，再次打开 Codex Quota.app 可回到此设置。"
        alert.accessoryView = fields
        alert.addButton(withTitle: "应用")
        alert.addButton(withTitle: "取消")
        NSApp.activate()
        alert.addButton(withTitle: "用量分析…")
        let response = alert.runModal()
        if response == .alertThirdButtonReturn { showUsage(); return }
        guard response == .alertFirstButtonReturn else { return }
        displayOptions.menuBar = menuBar.state == .on
        displayOptions.inlineOverlay = inline.state == .on
        displayOptions.save()
        placementGeneration += 1
        lastQuotaRead = -.infinity
        applyDisplayOptions()
    }

    private func makePanel(size: CGSize) -> (NSPanel, NSTextField, QuotaRingView) {
        let frame = CGRect(origin: .zero, size: size)
        let panel = NSPanel(contentRect: frame, styleMask: [.borderless, .nonactivatingPanel],
                            backing: .buffered, defer: false)
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = false
        panel.ignoresMouseEvents = true
        panel.level = .floating
        panel.collectionBehavior = [.moveToActiveSpace, .fullScreenAuxiliary, .ignoresCycle]

        let background = NSVisualEffectView(frame: frame)
        background.material = .hudWindow
        background.state = .active
        background.wantsLayer = true
        background.layer?.cornerRadius = 6
        background.layer?.masksToBounds = true
        let label = NSTextField(labelWithString: "")
        label.font = .systemFont(ofSize: 10, weight: .medium)
        label.alignment = .center
        label.maximumNumberOfLines = 1
        label.lineBreakMode = .byClipping
        background.addSubview(label)
        let rings = QuotaRingView(frame: frame)
        rings.autoresizingMask = [.width, .height]
        rings.setAccessibilityElement(false)
        background.addSubview(rings, positioned: .above, relativeTo: label)
        panel.contentView = background
        return (panel, label, rings)
    }

    @objc private func requestPermission() {
        let key = kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String
        _ = AXIsProcessTrustedWithOptions([key: true] as CFDictionary)
    }

    @objc private func requestScreenPermission() {
        if !CGRequestScreenCaptureAccess(),
           let settings = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture") {
            NSWorkspace.shared.open(settings)
        }
    }

    @objc private func quitApp() { NSApp.terminate(nil) }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !displayOptions.menuBar {
            showDisplaySettings()
        } else if displayOptions.inlineOverlay, calibration == nil {
            beginCalibration()
        }
        return false
    }

    @objc private func beginCalibration() {
        guard displayOptions.inlineOverlay, !calibrationPending else { return }
        calibrationPending = true
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = "定位 Codex 额度条"
        alert.informativeText = "点「开始定位」后，切回 Codex 主会话，在 8 秒内把鼠标移到模型按钮或滑杆图标的左边缘，保持不动。额度条会放在指针左侧。"
        alert.addButton(withTitle: "开始定位")
        alert.addButton(withTitle: "取消")
        guard alert.runModal() == .alertFirstButtonReturn else {
            calibrationPending = false
            return
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 8) { [weak self] in
            self?.finishCalibration()
        }
    }

    private func finishCalibration() {
        calibrationPending = false
        guard displayOptions.inlineOverlay, let active = NSWorkspace.shared.frontmostApplication,
              active.bundleIdentifier == codexIdentifier,
              let window = PopupCapture.foregroundWindow(pid: active.processIdentifier),
              let point = CGEvent(source: nil)?.location,
              let newCalibration = CalibratedFooter(pointer: point, window: window.frame, size: size) else {
            log.notice("Calibration: target-unavailable")
            updateStatus("定位未保存。请切回 Codex 并指向模型按钮左边缘后重试", code: "calibration-target-unavailable")
            return
        }
        calibration = newCalibration
        if let data = try? JSONEncoder().encode(newCalibration) {
            UserDefaults.standard.set(data, forKey: calibrationKey)
        }
        tick()
        log.notice("Calibration: saved")
    }

    @objc private func frontmostChanged() {
        if NSWorkspace.shared.frontmostApplication?.bundleIdentifier != codexIdentifier {
            panel?.orderOut(nil)
        }
        tick()
    }

    private func tick() {
        guard displayOptions.hasVisibleSurface else { return }
        let trusted = AXIsProcessTrusted()
        let mayCapture = CGPreflightScreenCaptureAccess()
        if trusted != accessibilityTrusted {
            accessibilityTrusted = trusted
            accessibilityPlacement = AccessibilityPlacement()
            placementGeneration += 1
            lastQuotaRead = -.infinity
        }
        let permissions = "accessibility=\(trusted) screen=\(mayCapture)"
        if permissionState != permissions {
            permissionState = permissions
            log.notice("Permissions: \(permissions, privacy: .public)")
        }
        menuBar?.accessibility.isHidden = trusted
        menuBar?.screenCapture.isHidden = mayCapture
        if let popup = popupReading, Date().timeIntervalSince(popup.date) >= 600
            || NSRunningApplication(processIdentifier: popup.pid) == nil {
            popupReading = nil
        }
        let foreground = NSWorkspace.shared.frontmostApplication
        let codex = foreground?.bundleIdentifier == codexIdentifier
            ? foreground : NSRunningApplication.runningApplications(withBundleIdentifier: codexIdentifier).first
        if sessionPID != codex?.processIdentifier {
            sessionPID = codex?.processIdentifier
            sessionQuota = SessionQuota()
            nextSessionRead = 0
            if popupReading?.pid != sessionPID { popupReading = nil }
            quota = Quota()
        }
        if let sessionPID { readSessionQuota(pid: sessionPID) }
        updateMenuBar()
        guard let app = foreground, app.bundleIdentifier == codexIdentifier else {
            reset()
            if visibleQuota == Quota() {
                updateStatus("等待 Codex 本机会话额度", code: "waiting-for-codex")
            }
            return
        }
        let pid = app.processIdentifier
        if visiblePID != pid {
            reset()
            visiblePID = pid
        }
        let window = PopupCapture.foregroundWindow(pid: pid)
        if window != placementWindow {
            placementWindow = window
            placementGeneration += 1
            accessibilityPlacement = AccessibilityPlacement()
            popupWatch = PopupWatch()
            clearVisualFooter()
        }
        let needsPlacement = displayOptions.inlineOverlay
        calibratedFrame = needsPlacement ? window.flatMap { calibration?.frame(in: $0.frame, size: self.size) } : nil
        if mayCapture {
            let awaitingLocalSources = sessionReadInFlight && sessionQuota.recordedAt == nil
                || (trusted && (!lastQuotaRead.isFinite || (inFlight && quota == Quota())))
            readPopup(pid: pid, window: window, awaitingLocalSources: awaitingLocalSources)
            if needsPlacement, let window, footerRoute.shouldCapture { locateFooter(pid: pid, window: window) }
        } else {
            popupWatch = PopupWatch()
            clearVisualFooter()
        }
        guard trusted else {
            quota = Quota()
            renderPanel()
            if visibleQuota == Quota() {
                updateStatus("等待 Codex 本机会话额度", code: "waiting-for-local-quota")
            }
            return
        }
        renderPanel()
        guard !inFlight else { return }
        let now = ProcessInfo.processInfo.systemUptime
        let refresh = now - lastQuotaRead >= 5
        guard refresh || needsPlacement else { return }
        inFlight = true
        let size = size
        let generation = placementGeneration
        worker.async { [weak self] in
            guard let self else { return }
            let result = self.reader.read(pid: pid, size: size, refreshQuota: refresh,
                                          needsPlacement: needsPlacement)
            DispatchQueue.main.async {
                self.inFlight = false
                guard self.visiblePID == pid, self.placementGeneration == generation,
                      AXIsProcessTrusted(), PopupCapture.foregroundWindow(pid: pid) == window,
                      NSWorkspace.shared.frontmostApplication?.processIdentifier == pid else { return }
                self.display(result)
            }
        }
    }

    private func reset() {
        panel?.orderOut(nil)
        if visiblePID != nil { placementGeneration += 1 }
        visiblePID = nil
        lastQuotaRead = -.infinity
        quota = Quota()
        accessibilityPlacement = AccessibilityPlacement()
        calibratedFrame = nil
        placementWindow = nil
        clearVisualFooter()
        popupWatch = PopupWatch()
        updateMenuBar()
    }

    private func clearVisualFooter() {
        visualFrame = nil
        footerProbe = nil
        nextFooterRead = 0
    }

    private var footerRoute: FooterRoute {
        FooterRoute(accessibility: accessibilityTrusted ? accessibilityPlacement.footer : .unavailable,
                    calibrated: calibratedFrame, visual: visualFrame)
    }

    private var visibleQuota: Quota {
        let now = Date()
        let fallback = sessionQuota.percentages(popup: popupReading?.quota ?? Quota(), popupDate: popupReading?.date, now: now)
        let fiveHoursExpired = sessionQuota.resets.fiveHours.map { $0 <= now } == true
        let weeklyExpired = sessionQuota.resets.weekly.map { $0 <= now } == true
        var current = quota
        current.fiveHours = sessionQuota.fiveHoursFromRefresh || fiveHoursExpired
            ? fallback.fiveHours : current.fiveHours ?? fallback.fiveHours
        current.weekly = sessionQuota.weeklyFromRefresh || weeklyExpired
            ? fallback.weekly : current.weekly ?? fallback.weekly
        return current
    }

    private func readSessionQuota(pid: pid_t) {
        let now = ProcessInfo.processInfo.systemUptime
        guard !sessionReadInFlight, now >= nextSessionRead else { return }
        sessionReadInFlight = true
        nextSessionRead = now + 5
        worker.async { [weak self] in
            guard let self else { return }
            let local = self.sessionReader.read()
            let result = QuotaRefreshCache.load()?.merge(into: local) ?? local
            DispatchQueue.main.async {
                self.sessionReadInFlight = false
                guard self.sessionPID == pid else { return }
                if self.sessionQuota != result, result.remaining != Quota() {
                    if result.fiveHoursFromRefresh || result.weeklyFromRefresh {
                        self.log.notice("Quota: scheduled-refresh-cache")
                    } else {
                        self.log.notice("Quota: session-log-refreshed")
                    }
                }
                self.sessionQuota = result
                self.updateMenuBar()
                if self.visiblePID == pid { self.renderPanel() }
            }
        }
    }

    private func quotaRows(_ quota: Quota) -> (String, String) {
        let times = sessionQuota.resets.labels()
        return ("5-hour · \(Quota.text(quota.fiveHours)) \(times.fiveHours)",
                "Weekly · \(Quota.text(quota.weekly)) \(times.weekly)")
    }

    private func updateMenuBar() {
        if let menuBar {
            let visible = visibleQuota
            let rows = quotaRows(visible)
            menuBar.item.button?.title = "5-hour \(Quota.text(visible.fiveHours)) · Weekly \(Quota.text(visible.weekly))"
            menuBar.item.button?.toolTip = rows.0 + "  |  " + rows.1
            let logDate = sessionQuota.remaining != Quota() ? sessionQuota.recordedAt : nil
            let popupDate = popupReading?.date
            let date = [logDate, popupDate].compactMap { $0 }.max()
            menuBar.lastRead.isHidden = quota != Quota() || date == nil
            if let date {
                let fromRefresh = sessionQuota.fiveHoursFromRefresh || sessionQuota.weeklyFromRefresh
                let source = date == logDate ? (fromRefresh ? "定时查询于 " : "本机会话更新于 ") : "弹层读取于 "
                menuBar.lastRead.title = source + date.formatted(date: .abbreviated, time: .shortened)
            }
            if visible != Quota() { menuBar.status.title = rows.0 + "  |  " + rows.1 }
        }
        let times = sessionQuota.resets.labels()
        let state = "five=\(times.fiveHours != "--") weekly=\(times.weekly != "--")"
        if state != resetDisplay {
            resetDisplay = state
            log.notice("Reset times: \(state, privacy: .public)")
        }
    }

    private func readPopup(pid: pid_t, window: CodexWindow?, awaitingLocalSources: Bool) {
        let now = ProcessInfo.processInfo.systemUptime
        let current = visibleQuota
        let candidate = current.fiveHours == nil || current.weekly == nil
            ? window.flatMap(PopupCapture.candidate(in:)) : nil
        let ready = !awaitingLocalSources && !popupInFlight && !footerInFlight && now >= nextPopupRead
        guard popupWatch.shouldRead(in: candidate?.window.frame, at: now, ready: ready), let candidate else { return }
        popupInFlight = true
        nextPopupRead = now + 2
        let generation = placementGeneration
        Task { @MainActor [weak self] in
            let result = await Task.detached(priority: .utility) {
                do { return .success(try await candidate.read(pid: pid)) as Result<Quota?, Error> }
                catch { return .failure(error) }
            }.value
            guard let self else { return }
            self.popupInFlight = false
            guard self.placementGeneration == generation, CGPreflightScreenCaptureAccess(),
                  NSWorkspace.shared.frontmostApplication?.processIdentifier == pid,
                  PopupCapture.foregroundWindow(pid: pid) == candidate.window else { return }
            switch result {
            case .success(let value?):
                self.popupReading = (value, Date(), pid)
                self.nextPopupRead = ProcessInfo.processInfo.systemUptime + 5
                self.updateMenuBar()
                self.logCapture("popup-read")
                self.nextSessionRead = 0
                self.readSessionQuota(pid: pid)
                self.renderPanel()
            case .success(nil):
                self.logCapture("waiting-for-popup")
            case .failure:
                self.nextPopupRead = ProcessInfo.processInfo.systemUptime + 5
                self.logCapture("capture-unavailable")
            }
        }
    }

    private func locateFooter(pid: pid_t, window: CodexWindow) {
        let now = ProcessInfo.processInfo.systemUptime
        guard !popupInFlight, !footerInFlight, now >= nextFooterRead else { return }
        footerInFlight = true
        nextFooterRead = now + 8
        let allowWindowFallback = now >= nextWindowFallback
        let size = size
        let priorProbe = footerProbe
        let generation = placementGeneration
        Task { @MainActor [weak self] in
            let update = await Task.detached(priority: .utility) { () -> (FooterResult, FooterProbe?)? in
                if let priorProbe,
                   let current = await PopupCapture.probeFooter(pid: pid, region: priorProbe.region),
                   current.pixels == priorProbe.pixels {
                    return nil
                }
                let result = await PopupCapture.locateFooter(pid: pid, window: window.frame, size: size,
                                                            allowWindowFallback: allowWindowFallback)
                guard let frame = result.frame else { return (result, nil) }
                let strip = CGRect(x: frame.minX, y: frame.midY - 24,
                                   width: window.frame.maxX - frame.minX, height: 48).integral
                let probe = await PopupCapture.probeFooter(pid: pid, region: strip)
                return (result, probe)
            }.value
            guard let self else { return }
            self.footerInFlight = false
            guard let (result, probe) = update else { return }
            if allowWindowFallback { self.nextWindowFallback = ProcessInfo.processInfo.systemUptime + 30 }
            guard self.visiblePID == pid, self.placementGeneration == generation,
                  self.footerRoute.shouldCapture, CGPreflightScreenCaptureAccess(),
                  PopupCapture.foregroundWindow(pid: pid) == window,
                  NSWorkspace.shared.frontmostApplication?.processIdentifier == pid else { return }
            self.visualFrame = result.frame
            self.footerProbe = probe
            if result.diagnostic != self.footerState {
                self.footerState = result.diagnostic
                self.log.notice("Footer: \(result.diagnostic, privacy: .public)")
            }
            self.renderPanel()
        }
    }

    private func logCapture(_ state: String) {
        if captureState != state {
            captureState = state
            log.notice("Capture: \(state, privacy: .public)")
        }
    }

    private func display(_ result: DesktopSnapshot) {
        let now = ProcessInfo.processInfo.systemUptime
        if result.quotaRefreshed {
            quota = result.quota
            lastQuotaRead = now
        }
        if displayOptions.inlineOverlay {
            accessibilityPlacement.update(frame: result.frame, inside: placementWindow?.frame, at: now)
            if case .positioned = accessibilityPlacement.footer { clearVisualFooter() }
            let accessibilityState = "window=\(result.windowFound) model=\(result.modelFound) editor=\(result.editorFound)"
                + " scanComplete=\(result.scanComplete) positioned=\(accessibilityPlacement.footer != .unavailable)"
            if result.quotaRefreshed, accessibilityState != accessibilityFooterState {
                accessibilityFooterState = accessibilityState
                log.notice("Accessibility placement: \(accessibilityState, privacy: .public)")
            }
        }
        renderPanel()
        let visible = visibleQuota
        let haveQuota = visible != Quota()
        let rows = quotaRows(visible)
        updateMenuBar()
        if !haveQuota, result.quotaRefreshed {
            if !result.windowFound {
                updateStatus("暂未读取到 Codex 主窗口", code: "window-unavailable")
            } else if result.usageFound {
                updateStatus("已找到 Usage，额度暂不可读", code: "usage-unreadable")
            } else if result.scanComplete {
                updateStatus("桌面端未发现可读的 Usage 控件", code: "usage-missing")
            } else {
                updateStatus("暂未在扫描范围内找到 Usage", code: "usage-scan-incomplete")
            }
        } else if haveQuota {
            let waitingForPlacement = displayOptions.inlineOverlay && panel?.isVisible != true
            let suffix = waitingForPlacement ? " · 等待输入框可用空间" : ""
            updateStatus(rows.0 + "  |  " + rows.1 + suffix,
                         code: waitingForPlacement ? "placement-unavailable" : "available")
        }
    }

    private func renderPanel() {
        guard displayOptions.inlineOverlay else { return }
        let path: String
        if let (frame, source) = footerRoute.anchor, let primaryScreen = NSScreen.screens.first {
            if panel == nil { (panel, label, rings) = makePanel(size: size) }
            guard let panel, let label, let rings else { return }
            let point = CGPoint(x: frame.minX, y: primaryScreen.frame.maxY - frame.maxY)
            let target = CGRect(origin: point, size: frame.size)
            if panel.frame != target {
                panel.setFrame(target, display: true)
            }
            let value = visibleQuota
            let rows = quotaRows(value)
            if renderedLine?.first != rows.0 || renderedLine?.second != rows.1 || renderedLine?.size != frame.size {
                let font = NSFont.systemFont(ofSize: 10, weight: .medium)
                let reserved = "\u{2002}\u{2002} "
                let firstPart = reserved + rows.0 + "  --  "
                let content = NSAttributedString(string: firstPart + reserved + rows.1,
                                                 attributes: [.font: font, .foregroundColor: NSColor.labelColor])
                label.attributedStringValue = content
                let labelHeight = ceil(content.boundingRect(with: frame.size, options: [.usesLineFragmentOrigin]).height) + 2
                label.frame = CGRect(x: 0, y: max(0, (frame.height - labelHeight) / 2),
                                     width: frame.width, height: min(labelHeight, frame.height))
                // Two en spaces reserve a ring-sized slot. The first space ends at its center.
                let line = CTLineCreateWithAttributedString(content)
                let left = max(0, (frame.width - CTLineGetTypographicBounds(line, nil, nil, nil)) / 2)
                let fiveHoursX = left + CTLineGetOffsetForStringIndex(line, 1, nil)
                let weeklyX = left + CTLineGetOffsetForStringIndex(line, firstPart.utf16.count + 1, nil)
                rings.update(quota: value, fiveHoursX: fiveHoursX, weeklyX: weeklyX)
                renderedLine = (rows.0, rows.1, frame.size)
            }
            if !panel.isVisible { panel.orderFrontRegardless() }
            if panel.isVisible {
                let suffix = value == Quota() ? "waiting" : "with-data-inline"
                path = "left-of-model-\(source.rawValue)-\(suffix)"
            } else {
                path = "panel-hidden"
            }
        } else {
            panel?.orderOut(nil)
            path = "waiting-for-model"
        }
        if path != currentPlacement {
            currentPlacement = path
            log.notice("Placement: \(path, privacy: .public)")
        }
    }

    private func updateStatus(_ title: String, code: String) {
        menuBar?.status.title = title
        if code != currentStatus {
            currentStatus = code
            log.notice("State: \(code, privacy: .public)")
        }
    }
}

let application = NSApplication.shared
let delegate = QuotaApplication()
application.delegate = delegate
application.setActivationPolicy(.accessory)
application.run()
