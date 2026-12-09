import Foundation

struct QuotaResets: Equatable {
    var fiveHours: Date?
    var weekly: Date?

    private static let fiveFormat = formatter("HH:mm")
    private static let weeklyFormat = formatter("MM/dd HH:mm")

    private static func formatter(_ format: String) -> DateFormatter {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = format
        return formatter
    }

    func labels(now: Date = Date()) -> (fiveHours: String, weekly: String) {
        func label(_ value: Date?, _ formatter: DateFormatter) -> String {
            guard let value, value > now else { return "--" }
            return formatter.string(from: value)
        }
        return (label(fiveHours, Self.fiveFormat), label(weekly, Self.weeklyFormat))
    }
}

struct SessionQuota: Equatable {
    var account: String?
    var recordedAt: Date?
    var remaining = Quota()
    var resets = QuotaResets()
    var fiveHoursFromRefresh = false
    var weeklyFromRefresh = false

    func percentages(popup: Quota, popupDate: Date?, now: Date = Date()) -> Quota {
        let popupIsNewer = (popupDate ?? .distantPast) >= (recordedAt ?? .distantPast)
        func select(logged: Int?, captured: Int?, reset: Date?) -> Int? {
            if let reset, reset <= now {
                guard let popupDate, popupDate >= reset else { return nil }
                return captured
            }
            return popupIsNewer ? captured ?? logged : logged ?? captured
        }
        var result = Quota()
        result.fiveHours = select(logged: remaining.fiveHours, captured: popup.fiveHours, reset: resets.fiveHours)
        result.weekly = select(logged: remaining.weekly, captured: popup.weekly, reset: resets.weekly)
        return result
    }
}

struct FiveHourWindowEvidence: Codable {
    let observedAt: Date
    let reset: Date
}

final class SessionQuotaReader {
    private struct Metadata: Decodable {
        struct Payload: Decodable {
            let originator: String?
            let creator_account_id: String?
        }
        let type: String
        let payload: Payload
    }

    private struct Event: Decodable {
        struct Payload: Decodable {
            struct Limits: Decodable {
                struct Window: Decodable {
                    let window_minutes: Int?
                    let resets_at: Int64?
                    let used_percent: Double?
                }
                let limit_id: String?
                let primary: Window?
                let secondary: Window?
            }
            let type: String
            let rate_limits: Limits?
        }
        let type: String
        let timestamp: String
        let payload: Payload
    }

    private struct Snapshot {
        let account: String
        let date: Date
        let remaining: Quota
        let resets: QuotaResets
    }

    private struct FileStamp: Equatable {
        let size: Int
        let modified: Date
    }

    private struct CachedFile {
        let stamp: FileStamp
        let snapshot: Snapshot?
    }

    private let root: URL
    private let manager = FileManager.default
    private let decoder = JSONDecoder()
    private let timestamp = ISO8601DateFormatter()
    private let fractionalTimestamp: ISO8601DateFormatter = {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions.insert(.withFractionalSeconds)
        return formatter
    }()
    private var cache: [URL: CachedFile] = [:]
    private(set) var hasAccountConflict = false
    private(set) var lastUsedFiveHourWindow: FiveHourWindowEvidence?
    private static let fileKeys: Set<URLResourceKey> = [.isDirectoryKey, .isRegularFileKey, .isSymbolicLinkKey,
                                                       .fileSizeKey, .contentModificationDateKey]

    init(root: URL? = nil, environment: [String: String] = ProcessInfo.processInfo.environment) {
        let codexHome = environment["CODEX_HOME"].flatMap { $0.isEmpty ? nil : URL(fileURLWithPath: $0) }
            ?? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".codex", isDirectory: true)
        self.root = root ?? codexHome.appendingPathComponent("sessions", isDirectory: true)
    }

    func read(now: Date = Date(), calendar: Calendar = .current) -> SessionQuota {
        let earliest = calendar.date(byAdding: .day, value: -1, to: calendar.startOfDay(for: now)) ?? now
        let files = recentFiles(since: earliest).sorted { first, second in
            if first.1.modified == second.1.modified { return first.0.path < second.0.path }
            return first.1.modified > second.1.modified
        }

        var nextCache: [URL: CachedFile] = [:]
        var accounts = Set<String>()
        var newest: Snapshot?
        var usedWindow: FiveHourWindowEvidence?
        for (url, stamp) in files.prefix(8) {
            let entry: CachedFile
            if let found = cache[url], found.stamp == stamp {
                entry = found
            } else {
                entry = CachedFile(stamp: stamp, snapshot: snapshot(at: url, size: stamp.size))
            }
            nextCache[url] = entry
            guard let snapshot = entry.snapshot, snapshot.date >= earliest,
                  snapshot.date <= now.addingTimeInterval(60) else { continue }
            accounts.insert(snapshot.account)
            if newest.map({ snapshot.date > $0.date }) ?? true { newest = snapshot }
            if snapshot.remaining.fiveHours.map({ $0 < 100 }) == true,
               let reset = snapshot.resets.fiveHours, reset > snapshot.date,
               usedWindow.map({ snapshot.date > $0.observedAt }) ?? true {
                usedWindow = FiveHourWindowEvidence(observedAt: snapshot.date, reset: reset)
            }
        }
        cache = nextCache
        hasAccountConflict = accounts.count > 1
        lastUsedFiveHourWindow = accounts.count == 1 ? usedWindow : nil
        guard accounts.count == 1, let newest else { return SessionQuota() }
        var remaining = newest.remaining
        if newest.resets.fiveHours.map({ $0 > now }) != true { remaining.fiveHours = nil }
        if newest.resets.weekly.map({ $0 > now }) != true { remaining.weekly = nil }
        return SessionQuota(account: newest.account, recordedAt: newest.date, remaining: remaining, resets: newest.resets)
    }

    private func recentFiles(since earliest: Date) -> [(URL, FileStamp)] {
        // Codex keeps appending to the directory used when a session started.
        guard let entries = manager.enumerator(at: root, includingPropertiesForKeys: Array(Self.fileKeys),
                                               options: [.skipsHiddenFiles]) else { return [] }
        var files: [(URL, FileStamp)] = []
        while let url = entries.nextObject() as? URL {
            guard let values = try? url.resourceValues(forKeys: Self.fileKeys),
                  values.isSymbolicLink != true else {
                entries.skipDescendants()
                continue
            }
            if values.isDirectory == true {
                if entries.level >= 4 { entries.skipDescendants() }
                continue
            }
            guard entries.level == 4, url.lastPathComponent.hasPrefix("rollout-"), url.pathExtension == "jsonl",
                  values.isRegularFile == true, let size = values.fileSize, size > 0,
                  let modified = values.contentModificationDate, modified >= earliest else { continue }
            files.append((url, FileStamp(size: size, modified: modified)))
        }
        return files
    }

    private func snapshot(at url: URL, size: Int) -> Snapshot? {
        guard let handle = try? FileHandle(forReadingFrom: url) else { return nil }
        defer { try? handle.close() }
        guard let head = try? handle.read(upToCount: 64 * 1024), let newline = head.firstIndex(of: 0x0a),
              let meta = try? decoder.decode(Metadata.self, from: head[..<newline]),
              meta.type == "session_meta", meta.payload.originator == "Codex Desktop",
              let account = meta.payload.creator_account_id, !account.isEmpty else { return nil }

        let offset = max(0, size - 256 * 1024)
        do { try handle.seek(toOffset: UInt64(offset)) } catch { return nil }
        guard let tail = try? handle.read(upToCount: size - offset) else { return nil }
        var lines = tail.split(separator: 0x0a, omittingEmptySubsequences: false)[...]
        if offset > 0, !lines.isEmpty { lines = lines.dropFirst() }
        for line in lines.reversed() where line.range(of: Self.tokenCount) != nil {
            guard let event = try? decoder.decode(Event.self, from: line),
                  event.type == "event_msg", event.payload.type == "token_count",
                  let limits = event.payload.rate_limits, limits.limit_id == "codex",
                  let date = fractionalTimestamp.date(from: event.timestamp) ?? timestamp.date(from: event.timestamp)
            else { continue }
            var resets = QuotaResets()
            var remaining = Quota()
            for window in [limits.primary, limits.secondary].compactMap({ $0 }) {
                guard let value = window.resets_at, value > 0 else { continue }
                let reset = Date(timeIntervalSince1970: Double(value))
                let percent = window.used_percent.flatMap { used in
                    (0...100).contains(used) ? Int((100 - used).rounded(.down)) : nil
                }
                switch window.window_minutes {
                case 300:
                    resets.fiveHours = reset
                    remaining.fiveHours = percent
                case 10_080:
                    resets.weekly = reset
                    remaining.weekly = percent
                default: break
                }
            }
            return Snapshot(account: account, date: date, remaining: remaining, resets: resets)
        }
        return nil
    }

    private static let tokenCount = Data("\"token_count\"".utf8)
}
