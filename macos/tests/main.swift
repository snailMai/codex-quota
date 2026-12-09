import CoreGraphics
import Foundation
import ImageIO
import AppKit
import ApplicationServices

var checkCount = 0
func check(_ condition: @autoclosure () -> Bool, _ name: String) {
    guard condition() else {
        FileHandle.standardError.write(Data("Failed: \(name)\n".utf8))
        exit(1)
    }
    checkCount += 1
}

func checkDisplayOptions() {
    let suite = "com.snailmai.codex-quota.test.\(UUID().uuidString)"
    let defaults = UserDefaults(suiteName: suite)!
    defer { defaults.removePersistentDomain(forName: suite) }

    var options = DisplayOptions(defaults: defaults)
    check(options.menuBar && options.inlineOverlay, "both quota displays are on by default")
    for (menuBar, inlineOverlay) in [(true, false), (false, true), (false, false), (true, true)] {
        options.menuBar = menuBar
        options.inlineOverlay = inlineOverlay
        options.save(to: defaults)
        let restored = DisplayOptions(defaults: UserDefaults(suiteName: suite)!)
        check(restored == options && restored.hasVisibleSurface == (menuBar || inlineOverlay),
              "restore independent quota display settings \(menuBar)/\(inlineOverlay)")
    }
}

checkDisplayOptions()

let both = Quota(usageDescriptions: ["5-hour usage: 21% left. Weekly usage: 56% left"])
check(both.fiveHours == 21 && both.weekly == 56, "Windows Usage description")
let separate = Quota(usageDescriptions: ["5-hour usage: 0% left", "Weekly usage: 100% left."])
check(separate.fiveHours == 0 && separate.weekly == 100, "separate labels and percentage limits")
let weekly = Quota(usageDescriptions: ["WEEKLY USAGE: 56% left."])
check(weekly.fiveHours == nil && weekly.weekly == 56, "weekly-only quota and mixed case")
let invalid = Quota(usageDescriptions: ["5-hour usage: 101% left. Weekly usage: 19% used."])
check(invalid == Quota(), "out-of-range and used percentages")
check(Quota(usageDescriptions: ["Context usage: 80%", "Remaining quota: 50%"]) == Quota(), "unrelated percentages")
check(Quota.text(nil) == "--" && Quota.text(0) == "0%", "missing value is distinct from zero")

let window = CGRect(x: 0, y: 0, width: 800, height: 600)
let editor = CGRect(x: 60, y: 460, width: 600, height: 64)
let model = CGRect(x: 530, y: 531, width: 100, height: 24)
let size = CGSize(width: 119, height: 21)
check(placement(model: model, editor: editor, window: window, size: size)
      == CGRect(x: 403, y: 532.5, width: 119, height: 21), "left of model selector")
check(placement(model: model.offsetBy(dx: -430, dy: 0), editor: editor, window: window, size: size)
      == nil, "insufficient room on the left")
check(placement(model: model.offsetBy(dx: 0, dy: -120), editor: editor, window: window, size: size)
      == nil, "button outside the composer footer")
check(placement(model: model.offsetBy(dx: 0, dy: 80), editor: editor, window: window, size: size)
      == nil, "offscreen button")
check(placement(model: model, editor: editor, window: window, size: size, leftBoundary: 494)
      == CGRect(x: 367, y: 532.5, width: 119, height: 21), "leaves the native context ring uncovered")
check(placement(model: model, editor: editor, window: window, size: size, leftBoundary: 170)
      == nil, "cannot fit to the left of the context ring")

func fragment(_ text: String, x: Double, y: Double) -> PopupText {
    PopupText(text: text, bounds: CGRect(x: x, y: y, width: 0.20, height: 0.04))
}
let popup = [
    fragment("Usage source: Your Plus plan", x: 0.19, y: 0.87),
    fragment("5-hour limit", x: 0.19, y: 0.65),
    fragment("Weekly limit", x: 0.19, y: 0.48),
    fragment("80% left", x: 0.78, y: 0.65),
    fragment("67% left", x: 0.78, y: 0.48),
    fragment("Credits", x: 0.19, y: 0.32),
    fragment("0 credits", x: 0.78, y: 0.32),
]
let expected = Quota(usageDescriptions: ["5-hour usage: 80% left. Weekly usage: 67% left"])
check(PopupQuota.parse(popup) == expected, "popup values matched by row")
check(PopupQuota.parse(Array(popup.dropFirst())) == nil, "unrelated percentages lack a usage marker")
check(PopupQuota.parse(popup.filter { $0.text != "67% left" }) == nil, "missing weekly value")
check(PopupQuota.parse(popup.map {
    $0.text == "80% left" ? fragment("180% left", x: 0.78, y: 0.65) : $0
}) == nil, "invalid popup percent")
check(PopupQuota.parse([
    fragment("Usage source: Your Plus plan", x: 0.19, y: 0.88),
    fragment("5-hour limit 80% left", x: 0.19, y: 0.65),
    fragment("Weekly limit 67% left", x: 0.19, y: 0.48),
]) == expected, "OCR returns an entire row as a single fragment")

let footer = CGRect(x: 0, y: 0, width: 900, height: 180)
let recognizedModel = CGRect(x: 640, y: 100, width: 132, height: 18)
let contextRing = CGRect(x: 606, y: 98, width: 20, height: 24)
check(FooterPlacement.frame(leftOf: recognizedModel, in: footer, size: size) { _ in true }
      == CGRect(x: 509, y: 98.5, width: 119, height: 21), "place left of the OCR model label")
let besideRing = FooterPlacement.frame(leftOf: recognizedModel, in: footer, size: size) {
    !$0.intersects(contextRing)
}
check(besideRing.map { $0.maxX + 4 <= contextRing.minX } == true, "keep the native context ring clear")
check(FooterPlacement.frame(leftOf: recognizedModel, in: footer, size: size) { _ in false } == nil,
      "hide when the full available gap is occupied")
let movedWindow = CGRect(x: -1800, y: 90, width: 1600, height: 900)
let largeWindow = CGRect(x: -4100, y: 80, width: 3840, height: 2160)
let largeCapture = FooterCaptureGeometry.windowCaptureSize(for: largeWindow.size, preferredScale: 2)
check(FooterCaptureGeometry.windowCaptureSize(for: CGSize(width: 800, height: 600), preferredScale: 2)
      == CGSize(width: 1600, height: 1200), "retain Retina resolution when the full window fits the pixel budget")
check(largeCapture.width * largeCapture.height <= 3 * 1024 * 1024
      && abs(largeCapture.width / largeCapture.height - largeWindow.width / largeWindow.height) < 0.002,
      "bound a large window while retaining its aspect ratio")
let largeFooter = FooterCaptureGeometry.bottomRegion(in: largeWindow, width: 1500, height: 340)
let largeFooterPixels = FooterCaptureGeometry.pixelRect(for: largeFooter, in: largeWindow, image: largeCapture)
check(largeFooterPixels.maxX == largeCapture.width && largeFooterPixels.maxY == largeCapture.height
      && largeFooterPixels.width > 0 && largeFooterPixels.height > 0,
      "retain bottom-right crop coordinates after scaling a window on a second display")
let movedFooter = FooterCaptureGeometry.bottomRegion(in: movedWindow, width: 1500, height: 340)
check(movedFooter == CGRect(x: -1700, y: 650, width: 1500, height: 340), "position on a left-side display")
check(FooterCaptureGeometry.pixelRect(for: movedFooter, in: movedWindow, image: movedWindow.size)
      == CGRect(x: 100, y: 560, width: 1500, height: 340), "map a non-Retina window capture")
check(FooterCaptureGeometry.pixelRect(for: movedFooter, in: movedWindow, image: CGSize(width: 3200, height: 1800))
      == CGRect(x: 200, y: 1120, width: 3000, height: 680), "map a Retina window capture")
let calibrated = CalibratedFooter(pointer: CGPoint(x: 640, y: 545), window: window, size: size)
check(calibrated?.frame(in: window, size: size) == CGRect(x: 513, y: 534.5, width: 119, height: 21),
      "store a precise model-left position")
check(calibrated?.frame(in: window.offsetBy(dx: -90, dy: 50), size: size)
      == CGRect(x: 423, y: 584.5, width: 119, height: 21), "follow the window when it moves")
check(calibrated?.frame(in: window.insetBy(dx: 30, dy: 0), size: size) == nil,
      "do not use an old calibration on a resized layout")
check(CalibratedFooter(pointer: CGPoint(x: 100, y: 540), window: window, size: size) == nil,
      "reject points outside the expected model toolbar")

if let fixture = CommandLine.arguments.dropFirst().first {
    let url = URL(fileURLWithPath: fixture) as CFURL
    let source = CGImageSourceCreateWithURL(url, nil)
    let image = source.flatMap { CGImageSourceCreateImageAtIndex($0, 0, nil) }
    let actual = image.flatMap { try? PopupQuota.read($0) }
    check(actual == expected, "Vision on the supplied quota popup")
    print("Quota popup screenshot OCR passed")
}
if CommandLine.arguments.count > 2 {
    let url = URL(fileURLWithPath: CommandLine.arguments[2]) as CFURL
    let source = CGImageSourceCreateWithURL(url, nil)
    let image = source.flatMap { CGImageSourceCreateImageAtIndex($0, 0, nil) }
    let frame = try image.flatMap {
        try FooterPlacement.find(in: $0, region: CGRect(x: 0, y: 0, width: $0.width, height: $0.height),
                                 size: size)
    }
    check(frame.map { $0.minX > 170 && $0.maxX < 525 && $0.midY > 260 && $0.midY < 286 } == true,
          "position in front of the model and clear of the existing circle in the supplied screenshot")
    print("Model-left screenshot placement passed")
}
if CommandLine.arguments.count > 3 {
    let url = URL(fileURLWithPath: CommandLine.arguments[3]) as CFURL
    let source = CGImageSourceCreateWithURL(url, nil)
    let image = source.flatMap { CGImageSourceCreateImageAtIndex($0, 0, nil) }
    let cropped = image?.cropping(to: CGRect(x: 135, y: 28, width: 2400, height: 400))
    let frame = try cropped.flatMap {
        try FooterPlacement.find(in: $0, region: CGRect(x: 67.5, y: 14, width: 1200, height: 200), size: size)
    }
    check(frame.map { $0.minX > 850 && $0.maxX < 1060 && $0.midY > 170 && $0.midY < 190 } == true,
          "place left of the icon-only model control in the supplied Retina screenshot")
    print("Icon-only model placement passed")
}
let logs = URL(fileURLWithPath: ProcessInfo.processInfo.environment["QUOTA_TEST_DIR"]!, isDirectory: true)
    .appendingPathComponent("sessions", isDirectory: true)
var utc = Calendar(identifier: .gregorian)
utc.timeZone = TimeZone(secondsFromGMT: 0)!
let logNow = ISO8601DateFormatter().date(from: "2026-12-06T00:00:00Z")!
let logDay = logs.appendingPathComponent("2026/12/06", isDirectory: true)
try FileManager.default.createDirectory(at: logDay, withIntermediateDirectories: true)
let five = Int(logNow.timeIntervalSince1970) + 7200
let seven = Int(logNow.timeIntervalSince1970) + 259200
func writeLog(_ name: String, account: String, source: String = "Codex Desktop",
              date: String = "2026-12-06T00:00:00.123Z", fiveUsed: Double = 24.5,
              weeklyUsed: Double = 51, directory: URL = logDay) throws {
    let meta = #"{"type":"session_meta","payload":{"originator":"\#(source)","creator_account_id":"\#(account)"}}"#
    let event = #"{"type":"event_msg","timestamp":"\#(date)","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"window_minutes":10080,"resets_at":\#(seven),"used_percent":\#(weeklyUsed)},"secondary":{"window_minutes":300,"resets_at":\#(five),"used_percent":\#(fiveUsed)}}}}"#
    try (meta + "\n" + event + "\n{\"type\":\"event_msg\",\"payload\":{\"type\":\"token_count\"")
        .write(to: directory.appendingPathComponent("rollout-" + name + ".jsonl"), atomically: true, encoding: .utf8)
}
try writeLog("desktop", account: "one")
try writeLog("terminal", account: "two", source: "codex-tui")
try writeLog("future", account: "three", date: "2026-12-06T10:00:00Z")
let sessionReader = SessionQuotaReader(root: logs)
let initial = sessionReader.read(now: logNow, calendar: utc)
let reset = initial.resets
check(reset.fiveHours?.timeIntervalSince1970 == Double(five) && reset.weekly?.timeIntervalSince1970 == Double(seven),
      "recover both desktop resets despite a partial tail, swapped windows, a CLI log and a future log")
check(sessionReader.read(now: Date(timeIntervalSince1970: Double(five)), calendar: utc).remaining.fiveHours == nil,
      "discard expired reset windows")
check(initial.remaining.fiveHours == 75 && initial.remaining.weekly == 49,
      "recover both remaining percentages from local metadata without opening the popup")
try writeLog("desktop-next", account: "one", date: "2026-12-06T00:00:01Z", fiveUsed: 44, weeklyUsed: 52)
let next = sessionReader.read(now: logNow.addingTimeInterval(2), calendar: utc)
check(next.remaining.fiveHours == 56 && next.remaining.weekly == 48,
      "a later local record updates both percentages without popup data")
let earlierPopup = Quota(usageDescriptions: ["5-hour usage: 80% left. Weekly usage: 67% left"])
check(next.percentages(popup: earlierPopup, popupDate: logNow, now: logNow) == next.remaining,
      "a newer session record supersedes a previously captured popup")
check(next.percentages(popup: earlierPopup, popupDate: logNow.addingTimeInterval(3), now: logNow) == earlierPopup,
      "a newer popup can still improve accuracy when the user opens it")
check(next.percentages(popup: earlierPopup, popupDate: logNow,
                       now: Date(timeIntervalSince1970: Double(five))).fiveHours == nil,
      "a popup sample from before a rollover cannot restore an expired reading")
try writeLog("desktop-later", account: "one", date: "2026-12-06T00:00:03Z", fiveUsed: 101, weeklyUsed: 100)
let invalidUsage = sessionReader.read(now: logNow.addingTimeInterval(4), calendar: utc)
check(invalidUsage.remaining.fiveHours == nil && invalidUsage.remaining.weekly == 0,
      "reject an invalid percentage and preserve a valid zero")
let oldDay = logs.appendingPathComponent("2026/11/01", isDirectory: true)
try FileManager.default.createDirectory(at: oldDay, withIntermediateDirectories: true)
try writeLog("long-running", account: "one", date: "2026-12-06T00:00:05Z", fiveUsed: 20,
             weeklyUsed: 14, directory: oldDay)
try writeLog("stale-other", account: "other-account", date: "2026-12-03T00:00:00Z", directory: oldDay)
let crossDay = sessionReader.read(now: logNow.addingTimeInterval(6), calendar: utc)
check(crossDay.remaining.fiveHours == 80 && crossDay.remaining.weekly == 86 && crossDay.resets == reset,
      "read current quotas from an older session directory and ignore stale events from a different account")
try writeLog("long-running", account: "one", date: "2026-12-06T00:00:07Z", fiveUsed: 30,
             weeklyUsed: 25, directory: oldDay)
let crossDayUpdate = sessionReader.read(now: logNow.addingTimeInterval(8), calendar: utc)
check(crossDayUpdate.remaining.fiveHours == 70 && crossDayUpdate.remaining.weekly == 75,
      "refresh the cached result when an older session is written to again")
try writeLog("other", account: "other-account")
check(sessionReader.read(now: logNow, calendar: utc) == SessionQuota() && sessionReader.hasAccountConflict,
      "suppress ambiguous accounts and distinguish them from missing session data")
let labels = reset.labels(now: logNow)
check(labels.fiveHours.range(of: #"^\d{2}:\d{2}$"#, options: .regularExpression) != nil
      && labels.weekly.range(of: #"^\d{2}/\d{2} \d{2}:\d{2}$"#, options: .regularExpression) != nil,
      "format both reset dates independently from a live percentage")
check(reset.labels(now: Date(timeIntervalSince1970: Double(five))).fiveHours == "--",
      "the view stops displaying a cached time when that window expires")
let due = Date(timeIntervalSince1970: Double(five))
let expired = SessionQuota(account: "one", recordedAt: logNow, resets: reset)
let newerReset = due.addingTimeInterval(3600)
var refresh = QuotaRefreshCache(account: "one")
let fiveAM = logNow.addingTimeInterval(5 * 3600)
check(!refresh.hasAttemptedCurrentSlot(at: logNow, calendar: utc), "the first calendar slot can query")
refresh.lastAttemptAt = fiveAM.addingTimeInterval(-60)
check(refresh.hasAttemptedCurrentSlot(at: fiveAM.addingTimeInterval(-1), calendar: utc),
      "a catch-up run consumes the latest calendar slot")
check(!refresh.hasAttemptedCurrentSlot(at: fiveAM, calendar: utc), "05:00 starts a new calendar slot")
refresh.lastAttemptAt = logNow.addingTimeInterval(20 * 3600)
check(refresh.hasAttemptedCurrentSlot(at: logNow.addingTimeInterval(24 * 3600 - 1), calendar: utc)
      && !refresh.hasAttemptedCurrentSlot(at: logNow.addingTimeInterval(24 * 3600), calendar: utc),
      "midnight starts a new slot after 20:00")
let legacyCache = try JSONDecoder().decode(QuotaRefreshCache.self,
    from: Data(#"{"account":"one","attemptedReset":100}"#.utf8))
check(!legacyCache.hasAttemptedCurrentSlot(at: logNow, calendar: utc),
      "a prior reset-based attempt does not consume a calendar slot")
refresh.reading = QuotaRefreshCache.Reading(fetchedAt: due, fiveHours: .init(remaining: 96, reset: newerReset),
                                           weekly: .init(remaining: 43, reset: reset.weekly))
let merged = refresh.merge(into: expired, now: due)
check(merged.remaining.fiveHours == 96 && merged.remaining.weekly == 43 && merged.resets.fiveHours == newerReset,
      "the float can show new percentages and reset times from the scheduled cache")
check(refresh.merge(into: expired, now: newerReset).remaining.fiveHours == nil,
      "a cached five-hour window cannot outlive its reset")
let anotherAccount = SessionQuota(account: "other", recordedAt: logNow, resets: reset)
check(refresh.merge(into: anotherAccount, now: due) == anotherAccount,
      "scheduled results never cross workspaces")
var newestLocal = initial
newestLocal.recordedAt = due.addingTimeInterval(1)
newestLocal.resets.fiveHours = newerReset
check(refresh.merge(into: newestLocal, now: due.addingTimeInterval(1)) == newestLocal,
      "valid newer native data still takes priority in the float")
let worstWeekly = "Weekly · 100% 12/31 23:59"
let widest = "◌ 5-hour · 100% 23:59  --  ◌ " + worstWeekly
check((widest as NSString).size(withAttributes: [.font: NSFont.systemFont(ofSize: 10, weight: .medium)]).width < 286,
      "full Windows-style layout fits on one line")
let singleLine = CGSize(width: 286, height: 22)
check(calibrated?.frame(in: window, size: singleLine)?.maxX == 632,
      "existing calibration keeps the right edge when switching to a longer single line")
if CommandLine.arguments.count > 3 {
    let url = URL(fileURLWithPath: CommandLine.arguments[3]) as CFURL
    let source = CGImageSourceCreateWithURL(url, nil)
    let image = source.flatMap { CGImageSourceCreateImageAtIndex($0, 0, nil) }
    let cropped = image?.cropping(to: CGRect(x: 135, y: 28, width: 2400, height: 400))
    let region = CGRect(x: 67.5, y: 14, width: 1200, height: 200)
    let frame = try cropped.flatMap { try FooterPlacement.find(in: $0, region: region, size: singleLine) }
    check(frame.map { $0.minX > 650 && $0.maxX < 1060 && $0.width == singleLine.width } == true,
          "fit the complete single line to the left of the icon in the supplied screenshot")
    print("Full single-line screenshot placement passed")
}
var hover = PopupWatch()
check(!hover.shouldRead(in: window, at: 0), "OCR does not start at pointer entry")
check(hover.shouldRead(in: window, at: 1), "OCR can start after hovering without a local reading")
check(!hover.shouldRead(in: window, at: 2, ready: false), "OCR waits while a local read or cooldown is pending")
check(hover.shouldRead(in: window, at: 3), "OCR retries once during the same hover")
check(!hover.shouldRead(in: window, at: 10), "OCR stops after the bounded retry")
check(!hover.shouldRead(in: nil, at: 11), "leaving the area cancels the hover")
check(!hover.shouldRead(in: window, at: 12) && hover.shouldRead(in: window, at: 13),
      "entering again restores the capture budget")

let helper = URL(fileURLWithPath: ProcessInfo.processInfo.environment["QUOTA_TEST_DIR"]!)
    .appendingPathComponent("CodexQuotaOCR")
let bitmap = CGContext(data: nil, width: 160, height: 100, bitsPerComponent: 8, bytesPerRow: 0,
                       space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
bitmap.setFillColor(CGColor(gray: 1, alpha: 1))
bitmap.fill(CGRect(x: 0, y: 0, width: 160, height: 100))
let blank = bitmap.makeImage()!
let blankReading: Quota? = try OCRProcess.recognize(.popup, image: blank, using: helper)
check(blankReading == nil, "the signed-helper protocol distinguishes a blank popup from failure")
do {
    let _: Quota? = try OCRProcess.recognize(.popup, image: blank, using: URL(fileURLWithPath: "/usr/bin/false"))
    check(false, "an early child exit must report failure")
} catch {
    // A closed pipe must not signal or terminate the app.
}
if CommandLine.arguments.count > 1 {
    let source = CGImageSourceCreateWithURL(URL(fileURLWithPath: CommandLine.arguments[1]) as CFURL, nil)!
    let image = CGImageSourceCreateImageAtIndex(source, 0, nil)!
    let isolated: Quota? = try OCRProcess.recognize(.popup, image: image, using: helper)
    let direct = try PopupQuota.read(image)
    check(isolated == direct && isolated != nil, "worker and direct OCR agree on the quota screenshot")
}
if CommandLine.arguments.count > 3 {
    let source = CGImageSourceCreateWithURL(URL(fileURLWithPath: CommandLine.arguments[3]) as CFURL, nil)!
    let image = CGImageSourceCreateImageAtIndex(source, 0, nil)!
    let cropped = image.cropping(to: CGRect(x: 135, y: 28, width: 2400, height: 400))!
    let region = CGRect(x: 67.5, y: 14, width: 1200, height: 200)
    let result: FooterResult = try OCRProcess.recognize(.footer(region: region, size: singleLine), image: cropped,
                                                       using: helper)
    let direct = try FooterPlacement.locate(in: cropped, region: region, size: singleLine)
    check(result.frame == direct.frame && result.frame != nil, "worker retains Retina geometry for the wide footer")
    let fast: FooterResult = try OCRProcess.recognize(.footer(region: region, size: singleLine, fast: true),
                                                     image: cropped, using: helper)
    check(fast.frame.map { frame in
        guard let reference = direct.frame else { return false }
        return abs(frame.minX - reference.minX) <= 4 && abs(frame.midY - reference.midY) <= 4
            && frame.size == reference.size
    } == true, "quick worker keeps the complete inline row at the Retina icon placement")
}
if CommandLine.arguments.count > 2 {
    let source = CGImageSourceCreateWithURL(URL(fileURLWithPath: CommandLine.arguments[2]) as CFURL, nil)!
    let image = CGImageSourceCreateImageAtIndex(source, 0, nil)!
    let region = CGRect(x: 0, y: 0, width: image.width, height: image.height)
    let fast: FooterResult = try OCRProcess.recognize(.footer(region: region, size: size, fast: true),
                                                     image: image, using: helper)
    // A low-quality miss keeps the full-resolution retry available.
    check(fast.frame.map { $0.minX > 170 && $0.maxX < 525 && $0.midY > 260 && $0.midY < 286 } ?? true,
          "quick text recognition only returns a clear placement left of the model")
}
let axFrame = CGRect(x: 310, y: 420, width: 286, height: 22)
let axWindow = CGRect(x: 0, y: 0, width: 900, height: 600)
var placementState = AccessibilityPlacement()
placementState.update(frame: nil, inside: axWindow, at: 1)
check(placementState.footer == .unavailable, "a missing initial AX placement enables fallback immediately")
placementState.update(frame: axFrame, inside: axWindow, at: 2)
placementState.update(frame: nil, inside: axWindow, at: 2.65)
check(placementState.footer == .positioned(axFrame), "keep a verified position through a brief AX miss")
placementState.update(frame: nil, inside: axWindow, at: 3.5)
check(placementState.footer == .unavailable, "fallback becomes available after sustained AX failure")
placementState.update(frame: axFrame, inside: axWindow, at: 4)
placementState.update(frame: nil, inside: nil, at: 4.1)
check(placementState.footer == .unavailable, "discard AX placement immediately when the window is gone")
let calibrationFrame = axFrame.offsetBy(dx: -10, dy: 0)
let screenshotFrame = axFrame.offsetBy(dx: -30, dy: 0)
let locatedByAX = FooterRoute(accessibility: .positioned(axFrame), calibrated: calibrationFrame,
                              visual: screenshotFrame)
check(locatedByAX.anchor?.source == .accessibility && locatedByAX.anchor?.frame == axFrame
      && !locatedByAX.shouldCapture, "use AX before any fallback and avoid location capture")
let awaitingAX = FooterRoute(accessibility: .waiting, calibrated: nil, visual: nil)
check(awaitingAX.anchor == nil && !awaitingAX.shouldCapture, "wait for the first AX result before capturing")
let calibratedWhileWaiting = FooterRoute(accessibility: .waiting, calibrated: calibrationFrame, visual: nil)
check(calibratedWhileWaiting.anchor?.source == .calibrated && !calibratedWhileWaiting.shouldCapture,
      "keep an existing calibration visible while AX is pending")
let calibratedWithoutAX = FooterRoute(accessibility: .unavailable, calibrated: calibrationFrame,
                                     visual: screenshotFrame)
check(calibratedWithoutAX.anchor?.source == .calibrated && !calibratedWithoutAX.shouldCapture,
      "use valid calibration without starting capture when AX is unavailable")
let captureWithoutAX = FooterRoute(accessibility: .unavailable, calibrated: nil, visual: nil)
check(captureWithoutAX.anchor == nil && captureWithoutAX.shouldCapture,
      "capture only after there is no AX position or calibration")
let recheckCapture = FooterRoute(accessibility: .unavailable, calibrated: nil, visual: screenshotFrame)
check(recheckCapture.anchor?.source == .ocr && recheckCapture.shouldCapture,
      "keep the screenshot anchor and allow its lightweight rechecks")
check(DesktopReader.isModelControl(role: kAXPopUpButtonRole, names: ["gpt-6.2 sol high"]),
      "recognize the macOS model selector when Codex exposes it as a pop-up button")
check(DesktopReader.isModelControl(role: kAXButtonRole, names: ["选择模型"]),
      "continue to recognize model selectors exposed as ordinary buttons")
check(!DesktopReader.isModelControl(role: kAXPopUpButtonRole, names: ["permissions"]),
      "an unrelated pop-up button cannot be used as the model anchor")
check(!DesktopReader.isModelControl(role: kAXStaticTextRole, names: ["gpt-6.2 sol high"]),
      "a model name in a text label cannot be used as the model anchor")
print("\(checkCount) macOS checks passed")
