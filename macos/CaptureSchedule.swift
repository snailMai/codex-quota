import CoreGraphics
import Foundation

enum AccessibilityFooter: Equatable {
    case waiting
    case unavailable
    case positioned(CGRect)
}

struct AccessibilityPlacement {
    private(set) var footer: AccessibilityFooter = .waiting
    private var confirmedAt = -Double.infinity

    mutating func update(frame: CGRect?, inside window: CGRect?, at now: TimeInterval) {
        if let frame, window?.insetBy(dx: -2, dy: -2).contains(frame) == true {
            footer = .positioned(frame)
            confirmedAt = now
        } else if window == nil || now - confirmedAt >= 1.5 {
            footer = .unavailable
        }
    }
}

struct FooterRoute {
    enum Source: String {
        case accessibility, calibrated, ocr
    }

    let anchor: (frame: CGRect, source: Source)?
    let shouldCapture: Bool

    init(accessibility: AccessibilityFooter, calibrated: CGRect?, visual: CGRect?) {
        if case .positioned(let frame) = accessibility {
            anchor = (frame, .accessibility)
            shouldCapture = false
        } else if let calibrated {
            anchor = (calibrated, .calibrated)
            shouldCapture = false
        } else {
            anchor = visual.map { ($0, .ocr) }
            shouldCapture = accessibility == .unavailable
        }
    }
}

struct PopupWatch {
    private var window: CGRect?
    private var enteredAt: TimeInterval?
    private var attempts = 0

    mutating func shouldRead(in candidate: CGRect?, at now: TimeInterval, ready: Bool = true) -> Bool {
        guard let candidate else {
            self = PopupWatch()
            return false
        }
        if window != candidate {
            window = candidate
            enteredAt = now
            attempts = 0
        }
        guard ready, attempts < 2, let enteredAt, now - enteredAt >= 0.6 else { return false }
        attempts += 1
        return true
    }
}

enum FooterCaptureGeometry {
    static func windowCaptureSize(for size: CGSize, preferredScale: CGFloat) -> CGSize {
        let pixelBudget: CGFloat = 3 * 1024 * 1024
        let scale = min(preferredScale, sqrt(pixelBudget / (size.width * size.height)))
        return CGSize(width: floor(size.width * scale), height: floor(size.height * scale))
    }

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
