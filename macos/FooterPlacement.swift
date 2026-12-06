import CoreGraphics
import Foundation
import Vision

enum FooterPlacement {
    private static let modelPattern = /(?i)\b(?:gpt[- ]?[0-9]+(?:\.[0-9]+)*|[0-9]+\.[0-9]+)(?:[ -]+(?:codex|sol|astra|terra|luna|mini|nano|low|medium|high|xhigh|max|ultra)){1,5}\b/
    private static let shortModelPattern = /(?i)\bgpt[\s\-‐‑–—]*[0-9]+(?:\.[0-9]+)*\b/

    static func find(in image: CGImage, region: CGRect, size: CGSize) throws -> CGRect? {
        try locate(in: image, region: region, size: size).frame
    }

    static func locate(in image: CGImage, region: CGRect, size: CGSize, fast: Bool = false) throws -> FooterResult {
        let request = VNRecognizeTextRequest()
        request.recognitionLevel = fast ? .fast : .accurate
        request.recognitionLanguages = ["en-US"]
        request.usesLanguageCorrection = false
        try VNImageRequestHandler(cgImage: image).perform([request])
        let observations = (request.results ?? []).compactMap { $0.topCandidates(1).first }
        func frame(_ normalized: CGRect) -> CGRect {
            return CGRect(x: normalized.minX * region.width,
                          y: (1 - normalized.maxY) * region.height,
                          width: normalized.width * region.width,
                          height: normalized.height * region.height)
        }
        let bounds = CGRect(origin: .zero, size: region.size)
        guard let pixels = FooterPixels(image) else { return .captureUnavailable }
        let hint = observations.compactMap { text -> CGRect? in
            let content = text.string.lowercased()
            guard ["work with codex", "ask codex", "与 codex 协作", "与 codex 一起工作"]
                .contains(where: content.contains),
                  let box = try? text.boundingBox(for: text.string.startIndex..<text.string.endIndex) else { return nil }
            return frame(box.boundingBox)
        }.filter { $0.midY >= bounds.height * 0.45 }.max(by: { $0.midY < $1.midY })
        let candidates = observations.compactMap { text -> CGRect? in
            let match = text.string.firstMatch(of: modelPattern)
                ?? (hint != nil ? text.string.firstMatch(of: shortModelPattern) : nil)
            guard let match, let box = try? text.boundingBox(for: match.range) else { return nil }
            let rect = frame(box.boundingBox)
            let aligned = hint.map { abs($0.midY - rect.midY) <= 22 } ?? (rect.midY >= bounds.midY)
            guard aligned, rect.height >= 5, rect.height <= 32, rect.midX >= bounds.width * 0.45 else { return nil }
            return rect
        }.sorted { $0.midY > $1.midY }

        func position(_ model: CGRect) -> CGRect? {
            Self.frame(leftOf: model, in: bounds, size: size) { pixels.isClear($0, in: bounds) }
        }
        if let localFrame = candidates.lazy.compactMap(position).first {
            return .placed(localFrame.offsetBy(dx: region.minX, dy: region.minY))
        }
        if let model = pixels.modelControl(in: bounds, hint: hint) {
            guard let localFrame = position(model) else { return .gapOccupied }
            return .placed(localFrame.offsetBy(dx: region.minX, dy: region.minY))
        }
        return candidates.isEmpty ? .modelMissing : .gapOccupied
    }

    static func frame(leftOf model: CGRect, in bounds: CGRect, size: CGSize,
                      isClear: (CGRect) -> Bool) -> CGRect? {
        let nearest = CGRect(x: model.minX - size.width - 12, y: model.midY - size.height / 2,
                             width: size.width, height: size.height)
        for shift in stride(from: 0, through: 240, by: 4) {
            let frame = nearest.offsetBy(dx: -CGFloat(shift), dy: 0)
            let clearance = frame.insetBy(dx: -4, dy: -2)
            guard bounds.contains(clearance) else { return nil }
            if isClear(clearance) { return frame }
        }
        return nil
    }
}

private struct FooterPixels {
    let width: Int
    let height: Int
    let rgba: [UInt8]

    init?(_ image: CGImage) {
        let width = image.width
        let height = image.height
        var data = [UInt8](repeating: 0, count: width * height * 4)
        let drawn = data.withUnsafeMutableBytes { buffer -> Bool in
            guard let context = CGContext(data: buffer.baseAddress, width: width, height: height,
                                          bitsPerComponent: 8, bytesPerRow: width * 4,
                                          space: CGColorSpaceCreateDeviceRGB(),
                                          bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else { return false }
            context.draw(image, in: CGRect(x: 0, y: 0, width: width, height: height))
            return true
        }
        guard drawn else { return nil }
        self.width = width
        self.height = height
        rgba = data
    }

    private func offset(_ x: Int, _ y: Int) -> Int { (y * width + x) * 4 }

    private func difference(_ a: Int, _ b: Int) -> Int {
        max(abs(Int(rgba[a]) - Int(rgba[b])),
            abs(Int(rgba[a + 1]) - Int(rgba[b + 1])),
            abs(Int(rgba[a + 2]) - Int(rgba[b + 2])))
    }

    func modelControl(in bounds: CGRect, hint: CGRect?) -> CGRect? {
        let scaleX = CGFloat(width) / bounds.width
        let scaleY = CGFloat(height) / bounds.height
        let startX = max(bounds.width - 420, hint.map { $0.maxX + 30 } ?? bounds.midX)
        let centers = hint.map { [$0.midY, $0.midY - 3, $0.midY + 3] }
            ?? stride(from: bounds.maxY - 17, through: max(bounds.midY, bounds.maxY - 85), by: -4).map { $0 }
        for center in centers {
            let row = Int(center * scaleY)
            let halfHeight = max(2, Int(8 * scaleY))
            let edgeY = row - max(halfHeight + 1, Int(15 * scaleY))
            guard edgeY >= 0, row + halfHeight < height else { continue }
            let firstX = max(0, Int(startX * scaleX))
            guard firstX < width else { continue }
            var spans: [ClosedRange<Int>] = []
            var start: Int?
            var end = 0
            let gap = max(1, Int(3 * scaleX))
            for x in firstX..<width {
                let reference = offset(x, edgeY)
                guard rgba[reference + 3] >= 245,
                      (row - halfHeight...row + halfHeight).contains(where: {
                          difference(reference, offset(x, $0)) > 23
                      }) else { continue }
                if let previous = start, x - end > gap {
                    spans.append(previous...end)
                    start = nil
                }
                if start == nil { start = x }
                end = x
            }
            if let start { spans.append(start...end) }
            let controls = spans.filter { let points = CGFloat($0.count) / scaleX; return (5...34).contains(points) }
            guard controls.count >= 3 else { continue }
            for index in (0...(controls.count - 3)).reversed() {
                let model = controls[index]
                let mic = controls[index + 1]
                let send = controls[index + 2]
                func centerX(_ range: ClosedRange<Int>) -> CGFloat {
                    CGFloat(range.lowerBound + range.upperBound) / (2 * scaleX)
                }
                let firstSpacing = centerX(mic) - centerX(model)
                let secondSpacing = centerX(send) - centerX(mic)
                guard (21...45).contains(firstSpacing), (21...45).contains(secondSpacing),
                      abs(firstSpacing - secondSpacing) < 11,
                      CGFloat(send.count) >= CGFloat(mic.count) * 1.25,
                      hasSliderTracks(model, row: row, halfHeight: halfHeight, referenceRow: edgeY) else { continue }
                return CGRect(x: CGFloat(model.lowerBound) / scaleX - 3, y: center - 8,
                              width: CGFloat(model.count) / scaleX + 6, height: 16)
            }
        }
        return nil
    }

    private func hasSliderTracks(_ columns: ClosedRange<Int>, row: Int, halfHeight: Int, referenceRow: Int) -> Bool {
        let rows = (row - halfHeight...row + halfHeight).map { y in
            columns.reduce(0) { count, x in
                count + (difference(offset(x, referenceRow), offset(x, y)) > 23 ? 1 : 0)
            }
        }
        let shoulder = max(2, rows.count / 5)
        let leftPeak = rows.prefix(halfHeight).max() ?? 0
        let rightPeak = rows.suffix(halfHeight).max() ?? 0
        let middle = rows.dropFirst(halfHeight - shoulder / 2).prefix(shoulder).min() ?? 0
        return min(leftPeak, rightPeak) * 2 >= columns.count && middle * 2 < min(leftPeak, rightPeak)
    }

    func isClear(_ rect: CGRect, in bounds: CGRect) -> Bool {
        let xScale = CGFloat(width) / bounds.width
        let yScale = CGFloat(height) / bounds.height
        let x0 = Int(rect.minX * xScale)
        let x1 = min(width, Int(rect.maxX * xScale))
        let y0 = Int(rect.minY * yScale)
        let y1 = min(height, Int(rect.maxY * yScale))
        guard x0 >= 0, y0 >= 0, x0 < x1, y0 < y1 else { return false }

        // Estimate the background on each row so a soft window shadow does
        // not look like a control. Abrupt edges and local contrast still fail.
        let step = max(1, Int(min(xScale, yScale)))
        var previous: Int?
        for y in stride(from: y0, to: y1, by: step) {
            let references = [offset(x0, y), offset((x0 + x1) / 2, y), offset(x1 - 1, y)]
            guard let reference = references.min(by: { left, right in
                references.map { difference(left, $0) }.reduce(0, +)
                    < references.map { difference(right, $0) }.reduce(0, +)
            }), rgba[reference + 3] >= 90 else { return false }
            if let previous, difference(previous, reference) > 22 { return false }
            previous = reference
            var contrast = 0
            for x in stride(from: x0, to: x1, by: step) {
                let pixel = offset(x, y)
                if abs(Int(rgba[pixel + 3]) - Int(rgba[reference + 3])) > 22 || difference(reference, pixel) > 18 {
                    contrast += 1
                    if contrast >= 3 { return false }
                }
            }
        }
        return true
    }
}
