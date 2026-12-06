import CoreGraphics
import Foundation
import Vision

struct PopupText {
    let text: String
    let bounds: CGRect
}

enum PopupQuota {
    private static let labels = [/^(?:5-hour limit|5 小时限额|5 小时额度)/, /^(?:weekly limit|每周限额|每周额度)/]
    private static let percentage = /([0-9]{1,3})\s*%\s*(?:left\b|剩余|$)/

    static func read(_ image: CGImage) throws -> Quota? {
        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.recognitionLanguages = ["en-US", "zh-Hans"]
        request.usesLanguageCorrection = false
        try VNImageRequestHandler(cgImage: image).perform([request])
        return parse((request.results ?? []).compactMap { result in
            result.topCandidates(1).first.map { PopupText(text: $0.string, bounds: result.boundingBox) }
        })
    }

    static func parse(_ fragments: [PopupText]) -> Quota? {
        let text = fragments.map { PopupText(text: $0.text.lowercased(), bounds: $0.bounds) }
        guard text.contains(where: {
            $0.text.contains("usage source") || $0.text.contains("manage usage")
                || $0.text.contains("用量来源") || $0.text.contains("管理用量")
        }) else { return nil }

        func percent(_ string: String) -> Int? {
            guard let match = string.firstMatch(of: percentage), let value = Int(match.1),
                  (0...100).contains(value) else { return nil }
            return value
        }

        func reading(for pattern: Regex<Substring>) -> (value: Int, row: CGRect)? {
            for label in text where label.text.firstMatch(of: pattern) != nil {
                if let value = percent(label.text) { return (value, label.bounds) }
                let candidates = text.filter {
                    let tolerance = max(label.bounds.height, $0.bounds.height) * 0.7
                    return $0.bounds.minX >= label.bounds.maxX - 0.01
                        && abs($0.bounds.midY - label.bounds.midY) <= tolerance
                }.sorted { $0.bounds.minX < $1.bounds.minX }
                for value in candidates {
                    if let percent = percent(value.text) { return (percent, label.bounds) }
                }
            }
            return nil
        }

        guard let five = reading(for: labels[0]), let weekly = reading(for: labels[1]),
              five.row.midY > weekly.row.midY, abs(five.row.minX - weekly.row.minX) <= 0.05 else { return nil }
        var quota = Quota()
        quota.fiveHours = five.value
        quota.weekly = weekly.value
        return quota
    }
}
