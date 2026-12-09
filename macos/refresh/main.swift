import Darwin
import Foundation
import OSLog

private let log = Logger(subsystem: "com.snailmai.codex-quota", category: "scheduled-refresh")
private let fiveHours: TimeInterval = 5 * 3600
private let boundaryGrace: TimeInterval = 60
private let slotGrace: TimeInterval = 120

#if QUOTA_REFRESH_TEST
private let clockOffset = Double(ProcessInfo.processInfo.environment["QUOTA_REFRESH_CLOCK_OFFSET"] ?? "0") ?? 0
private let triggerTimeout: TimeInterval = 6
private func currentTime() -> Date { Date().addingTimeInterval(clockOffset) }
#else
private let triggerTimeout: TimeInterval = 110
private func currentTime() -> Date { Date() }
#endif

private enum RefreshError: Error {
    case unexpectedResponse, differentAccount, missingFiveHourWindow, turnFailed
}

private struct RateLimitsResponse: Decodable {
    struct Bucket: Decodable {
        struct Window: Decodable {
            let usedPercent: Double?
            let windowDurationMins: Int?
            let resetsAt: Int64?
            var reset: Date? {
                resetsAt.flatMap { $0 > 0 ? Date(timeIntervalSince1970: Double($0)) : nil }
            }

            func reading(at now: Date) -> QuotaRefreshCache.Window? {
                guard let used = usedPercent, used.isFinite, (0...100).contains(used) else { return nil }
                guard reset.map({ $0 > now }) != false else { return nil }
                return QuotaRefreshCache.Window(remaining: Int((100 - used).rounded(.down)), reset: reset)
            }
        }

        let limitId: String?
        let planType: String?
        let primary: Window?
        let secondary: Window?
    }

    let rateLimits: Bucket?
    let rateLimitsByLimitId: [String: Bucket]?
    let accountId: String?
    let ordinaryUsageAllowed: Bool?

    private var codex: Bucket? {
        rateLimitsByLimitId?["codex"] ?? (rateLimits?.limitId == "codex" ? rateLimits : nil)
    }

    private func window(_ minutes: Int) -> Bucket.Window? {
        [codex?.primary, codex?.secondary].compactMap { $0 }.first { $0.windowDurationMins == minutes }
    }

    func reading(at now: Date) throws -> QuotaRefreshCache.Reading {
        guard let five = window(300)?.reading(at: now) else {
            throw RefreshError.missingFiveHourWindow
        }
        let weekly = window(10_080)?.reading(at: now)
        return QuotaRefreshCache.Reading(fetchedAt: now, fiveHours: five, weekly: weekly)
    }

    func usedWindow(at now: Date) -> FiveHourWindowEvidence? {
        guard let five = window(300), let used = five.usedPercent, used > 0, used <= 100,
              let reset = five.reset, reset > now else { return nil }
        return FiveHourWindowEvidence(observedAt: now, reset: reset)
    }

    func permitsNewWindow(at now: Date) -> Bool {
        guard ordinaryUsageAllowed == true, codex?.planType == "plus", let five = window(300),
              five.usedPercent == 0, let weekly = window(10_080)?.reading(at: now), weekly.remaining > 0 else {
            return false
        }
        // An empty window may report a provisional reset five hours from the read time.
        return five.reset.map { $0 <= now || abs($0.timeIntervalSince(now) - fiveHours) <= boundaryGrace } ?? true
    }
}

private func withAppServer(codex: URL, mayStartWindow: Bool, timeout seconds: TimeInterval,
                           run: (AppServer) throws -> Void) throws {
    let process = Process()
    let input = Pipe()
    let output = Pipe()
    process.executableURL = codex
    var arguments = ["app-server", "--listen", "stdio://", "-c", "analytics.enabled=false"]
    if mayStartWindow {
        arguments += ["--disable", "hooks", "--disable", "apps", "--disable", "shell_tool",
                      "--disable", "browser_use", "--disable", "computer_use", "--disable", "plugins",
                      "-c", "notify=[]"]
    }
    process.arguments = arguments
    process.currentDirectoryURL = FileManager.default.homeDirectoryForCurrentUser
    process.standardInput = input
    process.standardOutput = output
    process.standardError = FileHandle.nullDevice
    try process.run()
    let timeout = DispatchSource.makeTimerSource(queue: .global(qos: .utility))
    timeout.schedule(deadline: .now() + seconds)
    timeout.setEventHandler {
        if process.isRunning { kill(process.processIdentifier, SIGKILL) }
    }
    timeout.resume()
    defer {
        try? input.fileHandleForWriting.close()
        if process.isRunning { process.terminate() }
        process.waitUntilExit()
        timeout.cancel()
    }

    try run(AppServer(input: input.fileHandleForWriting, output: output.fileHandleForReading))
}

private final class AppServer {
    struct CompletedTurn {
        let modelOutputObserved: Bool
    }

    private let input: FileHandle
    private let output: FileHandle
    private var pending = Data()
    private var nextID = 0

    init(input: FileHandle, output: FileHandle) {
        self.input = input
        self.output = output
    }

    private func send(_ message: [String: Any]) throws {
        var line = try JSONSerialization.data(withJSONObject: message)
        line.append(0x0A)
        try input.write(contentsOf: line)
    }

    private func begin(_ method: String, params: [String: Any]? = nil) throws -> Int {
        nextID += 1
        var message: [String: Any] = ["id": nextID, "method": method]
        if let params { message["params"] = params }
        try send(message)
        return nextID
    }

    private func receive() throws -> [String: Any] {
        while pending.count <= 1_048_576 {
            if let end = pending.firstIndex(of: 0x0A) {
                let line = Data(pending[..<end])
                pending.removeSubrange(...end)
                if let message = try? JSONSerialization.jsonObject(with: line) as? [String: Any] { return message }
                continue
            }
            let bytes = output.availableData
            guard !bytes.isEmpty else { break }
            pending.append(bytes)
        }
        throw RefreshError.unexpectedResponse
    }

    private func request(_ method: String, params: [String: Any]? = nil) throws -> [String: Any] {
        let id = try begin(method, params: params)
        while true {
            let message = try receive()
            guard message["id"] as? Int == id else { continue }
            guard let result = message["result"] as? [String: Any] else { throw RefreshError.unexpectedResponse }
            return result
        }
    }

    func connect() throws {
        _ = try request("initialize", params: [
            "clientInfo": ["name": "codex_quota", "version": "1.0"],
            "capabilities": ["experimentalApi": true]
        ])
        try send(["method": "initialized"])
    }

    func checkAccount(_ account: String) throws {
        let login = try request("accountSession/list", params: ["refreshWorkspaceMetadata": false])
        guard let activeID = login["activeSessionId"] as? String,
              let sessions = login["sessions"] as? [[String: Any]],
              let active = sessions.first(where: { $0["sessionId"] as? String == activeID }),
              active["selectedWorkspaceAccountId"] as? String == account else { throw RefreshError.differentAccount }
    }

    func readLimits(account: String) throws -> RateLimitsResponse {
        let data = try JSONSerialization.data(withJSONObject: request("account/rateLimits/read"))
        let limits = try JSONDecoder().decode(RateLimitsResponse.self, from: data)
        if let reported = limits.accountId, reported != account { throw RefreshError.differentAccount }
        return limits
    }

    func startWindow(cwd: URL, account: String, beforeSending: () throws -> Bool) throws -> CompletedTurn? {
        let snapshot = try request("config/read", params: ["cwd": cwd.path, "includeLayers": false])
        guard let config = snapshot["config"] as? [String: Any] else { throw RefreshError.unexpectedResponse }
        let servers = config["mcp_servers"] as? [String: Any] ?? [:]
        let disabledServers = servers.mapValues { _ in ["enabled": false] }
        let response = try request("thread/start", params: [
            "cwd": cwd.path, "ephemeral": true, "modelProvider": "openai",
            "sandbox": "read-only", "approvalPolicy": "never", "serviceTier": "default",
            "baseInstructions": "Reply only with OK. Do not use tools.",
            "config": ["mcp_servers": disabledServers, "web_search": "disabled", "project_doc_max_bytes": 0]
        ])
        guard let thread = response["thread"] as? [String: Any], let threadID = thread["id"] as? String,
              thread["ephemeral"] as? Bool == true, thread["modelProvider"] as? String == "openai" else {
            throw RefreshError.unexpectedResponse
        }
        try checkAccount(account)
        guard try beforeSending() else { return nil }
        let id = try begin("turn/start", params: [
            "threadId": threadID, "effort": "low", "input": [["type": "text", "text": "Reply only with OK."]]
        ])
        var turnID: String?
        var completed: [String: Any]?
        var outputTurnID: String?
        while true {
            let message = try receive()
            if message["id"] as? Int == id {
                guard let result = message["result"] as? [String: Any], let turn = result["turn"] as? [String: Any],
                      let identifier = turn["id"] as? String else { throw RefreshError.turnFailed }
                turnID = identifier
            } else if let params = message["params"] as? [String: Any], params["threadId"] as? String == threadID {
                switch message["method"] as? String {
                case "turn/completed":
                    completed = params["turn"] as? [String: Any]
                case "thread/tokenUsage/updated":
                    if let usage = params["tokenUsage"] as? [String: Any], let total = usage["total"] as? [String: Any],
                       let tokens = total["outputTokens"] as? Int, tokens > 0 {
                        outputTurnID = params["turnId"] as? String
                    }
                default: break
                }
            }
            if let turnID, completed?["id"] as? String == turnID {
                guard completed?["status"] as? String == "completed" else { throw RefreshError.turnFailed }
                return CompletedTurn(modelOutputObserved: outputTurnID == turnID)
            }
        }
    }
}

private func refresh(codex: URL, directory: URL, startWindow: Bool) throws {
    try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
    let lock = open(directory.appendingPathComponent("scheduled-usage.lock").path,
                    O_CREAT | O_RDWR | O_NOFOLLOW | O_CLOEXEC, 0o600)
    guard lock >= 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }
    defer { close(lock) }
    guard flock(lock, LOCK_EX | LOCK_NB) == 0 else {
        if errno == EWOULDBLOCK { return }
        throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO)
    }

    let now = currentTime()
    let previous = QuotaRefreshCache.load(from: directory)
    guard previous?.hasAttemptedCurrentSlot(at: now) != true else { return }
    let reader = SessionQuotaReader()
    var local = reader.read(now: now)
    guard !reader.hasAccountConflict, let account = local.account ?? previous?.account else { return }
    var cache = QuotaRefreshCache(account: account)
    if let previous, previous.account == account { cache = previous }
    if let reading = cache.reading, let five = reading.fiveHours, five.remaining < 100,
       let reset = five.reset, reset > reading.fetchedAt {
        cache.remember(FiveHourWindowEvidence(observedAt: reading.fetchedAt, reset: reset))
    }
    cache.remember(reader.lastUsedFiveHourWindow)
    cache.lastAttemptAt = now
    try cache.save(to: directory)
    log.notice("Scheduled refresh: started daily quota check")

    let deadline = QuotaRefreshCache.startOfSlot(at: now).addingTimeInterval(slotGrace)
    let mayStartWindow = startWindow && now <= deadline
    try withAppServer(codex: codex, mayStartWindow: mayStartWindow,
                      timeout: mayStartWindow ? triggerTimeout : 12) { server in
        func readAndSave() throws -> RateLimitsResponse {
            let limits = try server.readLimits(account: account)
            let fetchedAt = currentTime()
            cache.reading = try limits.reading(at: fetchedAt)
            cache.remember(limits.usedWindow(at: fetchedAt))
            try cache.save(to: directory)
            log.notice("Scheduled refresh: quota cache updated")
            return limits
        }

        func blockedUntil() -> Date {
            let confirmed = cache.lastUsedFiveHourWindow
            let pending = cache.lastTriggerAt.flatMap { trigger in
                let resolved = confirmed.map { $0.observedAt >= trigger &&
                    $0.reset >= trigger.addingTimeInterval(fiveHours - boundaryGrace) } ?? false
                return resolved ? nil : trigger.addingTimeInterval(fiveHours + boundaryGrace)
            }
            return [confirmed?.reset, local.resets.fiveHours, pending].compactMap { $0 }.max() ?? .distantPast
        }

        try server.connect()
        try server.checkAccount(account)
        var limits = try readAndSave()
        guard startWindow else { return }
        guard mayStartWindow else {
            log.notice("Scheduled window: skipped, outside the scheduled start period")
            return
        }

        let checkAt = currentTime()
        let until = blockedUntil()
        if until > checkAt {
            let readyAt = until.addingTimeInterval(2)
            guard readyAt <= checkAt.addingTimeInterval(boundaryGrace), readyAt <= deadline else {
                log.notice("Scheduled window: skipped, previous window still active")
                return
            }
            Thread.sleep(forTimeInterval: readyAt.timeIntervalSince(checkAt))
            local = reader.read(now: currentTime())
            guard !reader.hasAccountConflict, local.account == nil || local.account == account else {
                throw RefreshError.differentAccount
            }
            cache.remember(reader.lastUsedFiveHourWindow)
            try server.checkAccount(account)
            limits = try readAndSave()
        }

        let readyAt = currentTime()
        guard readyAt <= deadline, blockedUntil() <= readyAt else {
            log.notice("Scheduled window: skipped, previous window still active or start period passed")
            return
        }
        guard let previousWindow = cache.lastUsedFiveHourWindow, limits.permitsNewWindow(at: readyAt) else {
            log.notice("Scheduled window: skipped, expiry or included Plus quota could not be confirmed")
            return
        }

        let cwd = FileManager.default.temporaryDirectory.appendingPathComponent("quota-window-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: cwd, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: cwd) }
        do {
            let completed = try server.startWindow(cwd: cwd, account: account) {
                let sendAt = currentTime()
                guard sendAt <= deadline else { return false }
                let latest = reader.read(now: sendAt)
                guard !reader.hasAccountConflict, latest.account == nil || latest.account == account else {
                    throw RefreshError.differentAccount
                }
                guard latest.resets.fiveHours.map({ $0 <= sendAt }) != false else { return false }
                cache.lastTriggerAt = sendAt
                try cache.save(to: directory)
                log.notice("Scheduled window: submitting one Codex request at \(sendAt.ISO8601Format(), privacy: .public)")
                return true
            }
            guard let completed, let sentAt = cache.lastTriggerAt else {
                log.notice("Scheduled window: skipped, start conditions changed")
                return
            }
            let after = try readAndSave()
            guard let reading = cache.reading, let reset = reading.fiveHours?.reset, reset > previousWindow.reset,
                  abs(reset.timeIntervalSince(sentAt) - fiveHours) <= boundaryGrace,
                  completed.modelOutputObserved || after.usedWindow(at: reading.fetchedAt) != nil else {
                log.error("Scheduled window: request completed, new reset time unconfirmed")
                return
            }
            cache.remember(FiveHourWindowEvidence(observedAt: reading.fetchedAt, reset: reset))
            try cache.save(to: directory)
            log.notice("Scheduled window: next reset at \(reset.ISO8601Format(), privacy: .public)")
        } catch {
            log.error("Scheduled window: unable to verify a new window; no retry in this slot")
            throw error
        }
    }
}

let arguments = Array(CommandLine.arguments.dropFirst())
guard let codexPath = arguments.first, codexPath.hasPrefix("/"),
      arguments.count == 1 || arguments.dropFirst().elementsEqual(["--start-window"]) else { exit(64) }
umask(0o077)
signal(SIGPIPE, SIG_IGN)
let directory = ProcessInfo.processInfo.environment["CODEX_QUOTA_REFRESH_DIR"]
    .map { URL(fileURLWithPath: $0, isDirectory: true) } ?? QuotaRefreshCache.directory
do {
    try refresh(codex: URL(fileURLWithPath: codexPath), directory: directory, startWindow: arguments.count == 2)
} catch RefreshError.differentAccount {
    log.error("Scheduled refresh: active Codex workspace does not match the desktop session")
    exit(1)
} catch {
    log.error("Scheduled refresh: quota unavailable")
    exit(1)
}
