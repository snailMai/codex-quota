import Foundation

struct QuotaRefreshCache: Codable {
    struct Window: Codable {
        let remaining: Int
        let reset: Date?
    }

    struct Reading: Codable {
        let fetchedAt: Date
        let fiveHours: Window?
        let weekly: Window?
    }

    static let directory = FileManager.default.homeDirectoryForCurrentUser
        .appendingPathComponent("Library/Application Support/Codex Quota", isDirectory: true)
    static let fileName = "scheduled-usage.json"

    let account: String
    var lastAttemptAt: Date?
    var reading: Reading?
    var lastUsedFiveHourWindow: FiveHourWindowEvidence?
    var lastTriggerAt: Date?

    static func load(from directory: URL = Self.directory) -> Self? {
        guard let data = try? Data(contentsOf: directory.appendingPathComponent(fileName)) else { return nil }
        return try? JSONDecoder().decode(Self.self, from: data)
    }

    func save(to directory: URL) throws {
        let data = try JSONEncoder().encode(self)
        try data.write(to: directory.appendingPathComponent(Self.fileName), options: .atomic)
    }

    static func startOfSlot(at now: Date, calendar: Calendar = .current) -> Date {
        let hour = calendar.component(.hour, from: now)
        return calendar.date(bySettingHour: hour / 5 * 5, minute: 0, second: 0, of: now) ?? now
    }

    func hasAttemptedCurrentSlot(at now: Date, calendar: Calendar = .current) -> Bool {
        lastAttemptAt.map { $0 >= Self.startOfSlot(at: now, calendar: calendar) } ?? false
    }

    mutating func remember(_ evidence: FiveHourWindowEvidence?) {
        if let evidence, evidence.observedAt > (lastUsedFiveHourWindow?.observedAt ?? .distantPast) {
            lastUsedFiveHourWindow = evidence
        }
    }

    func merge(into local: SessionQuota, now: Date = Date()) -> SessionQuota {
        guard local.account == account, let reading, reading.fetchedAt <= now else { return local }
        let newer = reading.fetchedAt > (local.recordedAt ?? .distantPast)
        func use(_ window: Window?, ifMissing missing: Bool, duration: TimeInterval) -> Window? {
            guard let window, (0...100).contains(window.remaining),
                  (window.reset ?? reading.fetchedAt.addingTimeInterval(duration)) > now,
                  missing || newer else { return nil }
            return window
        }
        var merged = local
        if let five = use(reading.fiveHours, ifMissing: local.remaining.fiveHours == nil, duration: 5 * 3600) {
            merged.remaining.fiveHours = five.remaining
            merged.resets.fiveHours = five.reset
            merged.fiveHoursFromRefresh = true
        }
        if let weekly = use(reading.weekly, ifMissing: local.remaining.weekly == nil, duration: 7 * 24 * 3600) {
            merged.remaining.weekly = weekly.remaining
            merged.resets.weekly = weekly.reset
            merged.weeklyFromRefresh = true
        }
        if merged.fiveHoursFromRefresh || merged.weeklyFromRefresh {
            merged.recordedAt = max(local.recordedAt ?? .distantPast, reading.fetchedAt)
        }
        return merged
    }
}
