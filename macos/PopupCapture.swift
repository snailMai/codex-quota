import CoreGraphics
import Foundation
import ScreenCaptureKit

struct FooterProbe {
    let region: CGRect
    let pixels: Data
}

struct CodexWindow: Equatable {
    let id: CGWindowID
    let frame: CGRect
}

struct PopupCapture {
    let point: CGPoint
    let window: CodexWindow

    static func candidate(in window: CodexWindow) -> PopupCapture? {
        let frame = window.frame
        guard let point = CGEvent(source: nil)?.location,
              frame.contains(point),
              point.x - frame.minX <= 240, frame.maxY - point.y <= 200 else { return nil }
        return PopupCapture(point: point, window: window)
    }

    static func foregroundWindow(pid: pid_t) -> CodexWindow? {
        let windows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements],
                                                 kCGNullWindowID) as? [[String: Any]] ?? []
        return windows.lazy.compactMap { window -> CodexWindow? in
            guard window[kCGWindowOwnerPID as String] as? Int == Int(pid),
                  window[kCGWindowLayer as String] as? Int == 0,
                  let id = window[kCGWindowNumber as String] as? CGWindowID,
                  let data = window[kCGWindowBounds as String] as? [String: Any],
                  let frame = CGRect(dictionaryRepresentation: data as CFDictionary),
                  frame.width >= 400, frame.height >= 280 else { return nil }
            return CodexWindow(id: id, frame: frame)
        }.first
    }

    func read(pid: pid_t) async throws -> Quota? {
        let frame = window.frame
        let region = CGRect(x: frame.minX, y: frame.maxY - 470,
                            width: min(frame.width, 670), height: 470).intersection(frame)
        let content = try await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: true)
        if let quota = try await recognizePopup(pid: pid, region: region, content: content, scale: 1) {
            return quota
        }
        return try await recognizePopup(pid: pid, region: region, content: content, scale: 2)
    }

    private func recognizePopup(pid: pid_t, region: CGRect, content: SCShareableContent,
                                scale: CGFloat) async throws -> Quota? {
        guard let capture = try await Self.capture(pid: pid, near: point, region: region, content: content, scale: scale)
        else { return nil }
        return try OCRProcess.recognize(.popup, image: capture.image)
    }

    static func probeFooter(pid: pid_t, region: CGRect) async -> FooterProbe? {
        guard let capture = try? await capture(pid: pid, near: nil, region: region, scale: 1),
              capture.region == region else { return nil }
        return autoreleasepool {
            let width = 192
            let height = 16
            guard let context = CGContext(data: nil, width: width, height: height, bitsPerComponent: 8,
                                          bytesPerRow: width, space: CGColorSpaceCreateDeviceGray(),
                                          bitmapInfo: CGImageAlphaInfo.none.rawValue),
                  let pixels = context.data else { return nil }
            context.draw(capture.image, in: CGRect(x: 0, y: 0, width: width, height: height))
            return FooterProbe(region: region, pixels: Data(bytes: pixels, count: width * height))
        }
    }

    static func locateFooter(pid: pid_t, window: CGRect, size: CGSize, allowWindowFallback: Bool) async -> FooterResult {
        let region = FooterCaptureGeometry.bottomRegion(in: window, width: 1500, height: 260)
        guard let content = try? await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: true)
        else { return .captureUnavailable }
        if let cropped = try? await capture(pid: pid, near: nil, region: region, content: content, scale: 1) {
            let quick = recognizeFooter(cropped, size: size, fast: true)
            if quick.frame != nil { return quick }
        }

        // A window image supplies a second coordinate reference when a
        // display crop clips, scales, or otherwise misses the composer.
        let windowCrop = allowWindowFallback ? try? await captureWindowFooter(pid: pid, window: window, content: content) : nil
        if let windowCrop {
            let quick = recognizeFooter(windowCrop, size: size, fast: true)
            if quick.frame != nil { return quick }
        }

        let cropped = try? await capture(pid: pid, near: nil, region: region, content: content, scale: 2)
        let primary = cropped.map { recognizeFooter($0, size: size, fast: false) } ?? .captureUnavailable
        guard primary.frame == nil else { return primary }
        if let windowCrop {
            let fallback = recognizeFooter(windowCrop, size: size, fast: false)
            if case .captureUnavailable = primary { return fallback }
            if case .gapOccupied = fallback { return fallback }
            if fallback.frame != nil { return fallback }
        }
        return primary
    }

    private static func recognizeFooter(_ screenshot: (image: CGImage, region: CGRect), size: CGSize,
                                        fast: Bool) -> FooterResult {
        (try? OCRProcess.recognize(.footer(region: screenshot.region, size: size, fast: fast), image: screenshot.image))
            ?? .captureUnavailable
    }

    private static func captureWindowFooter(pid: pid_t, window: CGRect, content: SCShareableContent)
        async throws -> (image: CGImage, region: CGRect)? {
        guard let captureWindow = content.windows.first(where: {
            $0.owningApplication?.processID == pid && $0.windowLayer == 0
                && abs($0.frame.minX - window.minX) <= 2 && abs($0.frame.minY - window.minY) <= 2
                && abs($0.frame.width - window.width) <= 2 && abs($0.frame.height - window.height) <= 2
        }) else { return nil }
        let frame = captureWindow.frame
        let filter = SCContentFilter(desktopIndependentWindow: captureWindow)
        let scale: CGFloat
        if #available(macOS 14.2, *) { scale = min(2, max(1, CGFloat(filter.pointPixelScale))) }
        else { scale = 1 }
        let config = SCStreamConfiguration()
        let captureSize = FooterCaptureGeometry.windowCaptureSize(for: frame.size, preferredScale: scale)
        config.width = Int(captureSize.width)
        config.height = Int(captureSize.height)
        config.showsCursor = false
        if #available(macOS 14.2, *) { config.ignoreShadowsSingleWindow = true }
        let image = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config)
        let region = FooterCaptureGeometry.bottomRegion(in: frame, width: 1500, height: 340)
        let pixels = FooterCaptureGeometry.pixelRect(for: region, in: frame,
                                                    image: CGSize(width: image.width, height: image.height))
        guard let crop = image.cropping(to: pixels) else { return nil }
        return (crop, region)
    }

    private static func capture(pid: pid_t, near point: CGPoint?, region: CGRect,
                                content supplied: SCShareableContent? = nil, scale: CGFloat)
        async throws -> (image: CGImage, region: CGRect)? {
        let content: SCShareableContent
        if let supplied { content = supplied }
        else { content = try await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: true) }
        guard let application = content.applications.first(where: { $0.processID == pid }),
              let display = selectDisplay(content.displays, near: point, region: region) else { return nil }
        let clipped = region.intersection(display.frame).integral
        guard !clipped.isEmpty else { return nil }

        let filter = SCContentFilter(display: display, including: [application], exceptingWindows: [])
        let configuration = SCStreamConfiguration()
        configuration.sourceRect = clipped.offsetBy(dx: -display.frame.minX, dy: -display.frame.minY)
        configuration.width = Int(clipped.width * scale)
        configuration.height = Int(clipped.height * scale)
        configuration.showsCursor = false
        let image = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: configuration)
        return (image, clipped)
    }

    private static func selectDisplay(_ displays: [SCDisplay], near point: CGPoint?, region: CGRect) -> SCDisplay? {
        if let point { return displays.first(where: { $0.frame.contains(point) }) }
        func area(_ display: SCDisplay) -> CGFloat {
            let overlap = display.frame.intersection(region)
            return overlap.width * overlap.height
        }
        return displays.filter { $0.frame.intersects(region) }.max { area($0) < area($1) }
    }
}
