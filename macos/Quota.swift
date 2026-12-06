import CoreGraphics
import Foundation

struct Quota: Codable, Equatable {
    var fiveHours: Int?
    var weekly: Int?

    private static let descriptionPattern = /(?i)(?:^|[.\n]\s*)(5-hour|weekly) usage:\s*([0-9]{1,3})\s*% left(?=\s*(?:[.\n]|$))/

    init(usageDescriptions: [String] = []) {
        for description in usageDescriptions {
            for match in description.matches(of: Self.descriptionPattern) {
                guard let percent = Int(match.2), (0...100).contains(percent) else { continue }
                if match.1.lowercased() == "weekly" {
                    weekly = weekly ?? percent
                } else {
                    fiveHours = fiveHours ?? percent
                }
            }
        }
    }

    static func text(_ percent: Int?) -> String {
        percent.map { "\($0)%" } ?? "--"
    }
}

enum FooterResult: Codable {
    case placed(CGRect)
    case captureUnavailable
    case modelMissing
    case gapOccupied

    var frame: CGRect? {
        if case .placed(let frame) = self { return frame }
        return nil
    }

    var diagnostic: String {
        switch self {
        case .placed: return "model-left-gap-found"
        case .captureUnavailable: return "capture-unavailable"
        case .modelMissing: return "model-missing-from-capture"
        case .gapOccupied: return "model-found-no-clear-gap"
        }
    }
}

struct CalibratedFooter: Codable {
    let windowSize: CGSize
    let fromRight: CGFloat
    let fromBottom: CGFloat

    init?(pointer: CGPoint, window: CGRect, size: CGSize) {
        guard window.contains(pointer), pointer.x >= window.midX, pointer.y >= window.maxY - 280 else { return nil }
        windowSize = window.size
        fromRight = window.maxX - pointer.x
        fromBottom = window.maxY - pointer.y
        guard frame(in: window, size: size) != nil else { return nil }
    }

    func frame(in window: CGRect, size: CGSize) -> CGRect? {
        guard abs(window.width - windowSize.width) <= 4, abs(window.height - windowSize.height) <= 4 else {
            return nil
        }
        let rectangle = CGRect(x: window.maxX - fromRight - size.width - 8,
                               y: window.maxY - fromBottom - size.height / 2,
                               width: size.width, height: size.height)
        return window.contains(rectangle) ? rectangle : nil
    }
}

func placement(model: CGRect, editor: CGRect, window: CGRect, size: CGSize,
               leftBoundary: CGFloat? = nil) -> CGRect? {
    guard window.contains(model), editor.width >= size.width,
          model.midX >= editor.minX - 16, model.midX <= editor.maxX + 16,
          model.midY >= editor.maxY - 6, model.midY <= editor.maxY + 80 else { return nil }
    let boundary = min(model.minX, leftBoundary ?? model.minX)
    let frame = CGRect(x: boundary - size.width - 8, y: model.midY - size.height / 2,
                       width: size.width, height: size.height)
    guard frame.minX >= editor.minX, frame.minY >= editor.maxY - 4, window.contains(frame) else { return nil }
    return frame
}
