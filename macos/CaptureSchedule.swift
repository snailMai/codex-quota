import CoreGraphics
import Foundation

struct PopupWatch {
    private var window: CGRect?
    private var enteredAt: TimeInterval?
    private var attempted = false

    mutating func shouldRead(in candidate: CGRect?, at now: TimeInterval) -> Bool {
        guard let candidate else {
            self = PopupWatch()
            return false
        }
        if window != candidate {
            window = candidate
            enteredAt = now
            attempted = false
        }
        guard !attempted, let enteredAt, now - enteredAt >= 0.6 else { return false }
        attempted = true
        return true
    }
}

enum FooterCaptureGeometry {
    static func bottomRegion(in frame: CGRect, width: CGFloat, height: CGFloat) -> CGRect {
        let width = min(frame.width, width)
        let height = min(frame.height, height)
        return CGRect(x: frame.maxX - width, y: frame.maxY - height, width: width, height: height)
    }

    static func pixelRect(for region: CGRect, in window: CGRect, image: CGSize) -> CGRect {
        let xScale = image.width / window.width
        let yScale = image.height / window.height
        return CGRect(x: (region.minX - window.minX) * xScale,
                      y: (region.minY - window.minY) * yScale,
                      width: region.width * xScale, height: region.height * yScale)
            .integral.intersection(CGRect(origin: .zero, size: image))
    }
}
