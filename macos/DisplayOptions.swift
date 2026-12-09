import Foundation

struct DisplayOptions: Equatable {
    private static let menuBarKey = "showQuotaInMenuBar"
    private static let inlineOverlayKey = "showQuotaBesideComposer"

    var menuBar: Bool
    var inlineOverlay: Bool

    var hasVisibleSurface: Bool { menuBar || inlineOverlay }

    init(defaults: UserDefaults = .standard) {
        menuBar = defaults.object(forKey: Self.menuBarKey) as? Bool ?? true
        inlineOverlay = defaults.object(forKey: Self.inlineOverlayKey) as? Bool ?? true
    }

    func save(to defaults: UserDefaults = .standard) {
        defaults.set(menuBar, forKey: Self.menuBarKey)
        defaults.set(inlineOverlay, forKey: Self.inlineOverlayKey)
    }
}
