import ApplicationServices
import Foundation

struct DesktopSnapshot {
    var frame: CGRect?
    var windowFound = false
    var modelFound = false
    var editorFound = false
    var scanComplete = false
    var quotaRefreshed = false
    var usageFound = false
    var quota = Quota()
}

final class DesktopReader {
    private let system = AXUIElementCreateSystemWide()
    private static let modelName = /(?i)^(?:gpt[- ]?[0-9]+(?:\.[0-9]+)*|[0-9]+\.[0-9]+)(?:[ -]+[a-z][a-z0-9-]*)*$/
    private static let modelButtonRoles = [kAXButtonRole, kAXPopUpButtonRole, kAXMenuButtonRole]
    private static let usageNames = ["usage", "用量", "使用量", "用量限制", "使用情况", "使用情況"]
    private static let contextPrefixes = ["context usage:", "上下文用量：", "上下文使用情况：", "上下文使用情況：", "情境使用量："]
    private let labels = [kAXTitleAttribute, kAXDescriptionAttribute, kAXHelpAttribute]
    private var lastWindow: AXUIElement?
    private var anchor: (model: AXUIElement, editor: AXUIElement, leftControl: AXUIElement?)?

    init() {
        AXUIElementSetMessagingTimeout(system, 0.08)
    }

    func read(pid: pid_t, size: CGSize, refreshQuota: Bool, needsPlacement: Bool) -> DesktopSnapshot {
        let application = AXUIElementCreateApplication(pid)
        guard let window = relatedElement(application, kAXMainWindowAttribute)
                ?? relatedElement(application, kAXFocusedWindowAttribute),
              attribute(window, kAXMinimizedAttribute) as? Bool != true,
              let windowFrame = bounds(window) else {
            lastWindow = nil
            anchor = nil
            return DesktopSnapshot(quotaRefreshed: true)
        }

        let sameWindow = lastWindow.map { CFEqual($0, window) } ?? false
        lastWindow = window
        let readQuota = refreshQuota || !sameWindow
        if !sameWindow { anchor = nil }
        if !readQuota, !needsPlacement { return DesktopSnapshot(windowFound: true) }
        var target: CGRect?
        if needsPlacement, let anchor, let model = bounds(anchor.model), let editor = bounds(anchor.editor) {
            target = frame(model: anchor.model, modelFrame: model, editorFrame: editor,
                           window: window, windowFrame: windowFrame, pid: pid, size: size,
                           leftBoundary: anchor.leftControl.flatMap(bounds)?.minX)
        }
        let findAnchor = needsPlacement && target == nil
        var snapshot = DesktopSnapshot(frame: target, windowFound: true, modelFound: target != nil,
                                       editorFound: target != nil, quotaRefreshed: readQuota)
        if !readQuota && !findAnchor { return snapshot }

        var editors: [(AXUIElement, CGRect)] = []
        var models: [(AXUIElement, CGRect)] = []
        var contextControls: [(AXUIElement, CGRect)] = []
        var descriptions: [String] = []
        var pending = children(window).reversed().map { $0 }
        var visited = Set<AXUIElement>()
        var cursor = 0
        let deadline = ProcessInfo.processInfo.systemUptime + 0.22

        // Breadth-first traversal keeps large chat transcripts from taking the whole scan.
        while cursor < min(pending.count, 800), ProcessInfo.processInfo.systemUptime < deadline {
            let element = pending[cursor]
            cursor += 1
            guard visited.insert(element).inserted else { continue }
            let attributes = batch(element, [kAXRoleAttribute, "AXHidden", "AXDOMIdentifier"])
            guard let role = attributes.first as? String, attributes[1] as? Bool != true else { continue }
            let identifier = attributes[2] as? String
            if ["AXScrollBar", "AXMenu", "AXMenuBar", "AXStaticText", "AXLink"]
                .contains(role) {
                continue
            }
            if Self.modelButtonRoles.contains(role) || role == kAXImageRole {
                let values = batch(element, labels).compactMap { $0 as? String }
                let names = values.map { $0.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }
                if findAnchor, Self.isModelControl(role: role, names: names), let frame = bounds(element) {
                    models.append((element, frame))
                }
                if findAnchor, names.contains(where: { name in
                    Self.contextPrefixes.contains(where: name.hasPrefix)
                }), let frame = bounds(element) {
                    contextControls.append((element, frame))
                }
                if readQuota {
                    let quota = Quota(usageDescriptions: values)
                    if names.contains(where: Self.usageNames.contains)
                        || quota.fiveHours != nil || quota.weekly != nil {
                        snapshot.usageFound = true
                        descriptions.append(contentsOf: values)
                    }
                }
                continue
            }
            if role == kAXTextAreaRole {
                if findAnchor, let frame = bounds(element), frame.width >= 140 { editors.append((element, frame)) }
                continue
            }
            if role == kAXTextFieldRole, identifier?.localizedCaseInsensitiveContains("composer") == true {
                if findAnchor, let frame = bounds(element), frame.width >= 140 { editors.append((element, frame)) }
                continue
            }
            pending.append(contentsOf: children(element).reversed())
        }

        snapshot.scanComplete = cursor == pending.count
        snapshot.quota = Quota(usageDescriptions: descriptions)
        guard findAnchor else { return snapshot }
        snapshot.modelFound = !models.isEmpty
        snapshot.editorFound = !editors.isEmpty
        anchor = nil
        for (editor, editorFrame) in editors.sorted(by: { $0.1.maxY > $1.1.maxY }) {
            for (model, modelFrame) in models {
                let context = contextControls.filter {
                    $0.1.maxX <= modelFrame.minX && modelFrame.minX - $0.1.maxX <= 70
                        && abs($0.1.midY - modelFrame.midY) <= 8
                }.max { $0.1.maxX < $1.1.maxX }
                guard let target = frame(model: model, modelFrame: modelFrame, editorFrame: editorFrame,
                                         window: window, windowFrame: windowFrame, pid: pid, size: size,
                                         leftBoundary: context?.1.minX)
                else { continue }
                anchor = (model, editor, context?.0)
                snapshot.frame = target
                return snapshot
            }
        }
        return snapshot
    }

    static func isModelControl(role: String, names: [String]) -> Bool {
        modelButtonRoles.contains(role) && names.contains(where: isModel)
    }

    private static func isModel(_ name: String) -> Bool {
        ["select model", "选择模型", "選擇模型"].contains(name) || name.wholeMatch(of: modelName) != nil
    }

    private func frame(model: AXUIElement, modelFrame: CGRect, editorFrame: CGRect,
                       window: AXUIElement, windowFrame: CGRect, pid: pid_t, size: CGSize,
                       leftBoundary: CGFloat?) -> CGRect? {
        guard let target = placement(model: modelFrame, editor: editorFrame, window: windowFrame,
                                     size: size, leftBoundary: leftBoundary),
              hitModel(model, frame: modelFrame),
              isClear(target, window: window, pid: pid) else { return nil }
        return target
    }

    private func hit(_ point: CGPoint, in root: AXUIElement? = nil) -> AXUIElement? {
        var result: AXUIElement?
        guard AXUIElementCopyElementAtPosition(root ?? system, Float(point.x), Float(point.y), &result) == .success
        else { return nil }
        return result
    }

    private func hitModel(_ model: AXUIElement, frame: CGRect) -> Bool {
        // Codex can expose the label as a group while the edge hits the pop-up button.
        let inset = min(6, frame.width / 4)
        for x in [frame.midX, frame.maxX - inset, frame.minX + inset] {
            var element = hit(CGPoint(x: x, y: frame.midY))
            for _ in 0..<4 {
                guard let current = element else { break }
                if CFEqual(current, model) { return true }
                element = relatedElement(current, kAXParentAttribute)
            }
        }
        return false
    }

    private func isClear(_ target: CGRect, window: AXUIElement, pid: pid_t) -> Bool {
        let application = AXUIElementCreateApplication(pid)
        for fraction in [0.03, 0.25, 0.5, 0.75, 0.97] {
            let point = CGPoint(x: target.minX + target.width * fraction, y: target.midY)
            guard let element = hit(point, in: application) else { return false }
            var owner: pid_t = 0
            guard AXUIElementGetPid(element, &owner) == .success, owner == pid else { return false }
            if CFEqual(element, window) { continue }
            let role = attribute(element, kAXRoleAttribute) as? String
            guard [kAXGroupRole, "AXWebArea", kAXScrollAreaRole].contains(role ?? ""),
                  let frame = bounds(element), frame.contains(target) else { return false }
        }
        return true
    }

    private func children(_ element: AXUIElement) -> [AXUIElement] {
        var values: CFArray?
        var count: CFIndex = 0
        if AXUIElementGetAttributeValueCount(element, kAXChildrenAttribute as CFString, &count) == .success {
            guard count > 0 else { return [] }
            if AXUIElementCopyAttributeValues(element, kAXChildrenAttribute as CFString,
                max(0, count - 64), min(64, count), &values) == .success,
               let elements = values as? [AXUIElement] { return elements }
        }
        let elements = attribute(element, kAXChildrenAttribute) as? [AXUIElement] ?? []
        return Array(elements.suffix(64))
    }

    private func bounds(_ element: AXUIElement) -> CGRect? {
        let values = batch(element, [kAXPositionAttribute, kAXSizeAttribute])
        guard let position = values[0], let size = values[1],
              CFGetTypeID(position) == AXValueGetTypeID(), CFGetTypeID(size) == AXValueGetTypeID()
        else { return nil }
        var origin = CGPoint.zero
        var dimensions = CGSize.zero
        guard AXValueGetValue(position as! AXValue, .cgPoint, &origin),
              AXValueGetValue(size as! AXValue, .cgSize, &dimensions),
              [origin.x, origin.y, dimensions.width, dimensions.height].allSatisfy(\.isFinite),
              dimensions.width > 0, dimensions.height > 0 else { return nil }
        return CGRect(origin: origin, size: dimensions)
    }

    private func batch(_ element: AXUIElement, _ names: [String]) -> [CFTypeRef?] {
        var values: CFArray?
        if AXUIElementCopyMultipleAttributeValues(element, names as CFArray, [], &values) == .success,
           let result = values as? [CFTypeRef], result.count == names.count {
            return result.map { CFGetTypeID($0) == CFNullGetTypeID() ? nil : $0 }
        }
        return names.map { attribute(element, $0) }
    }

    private func attribute(_ element: AXUIElement, _ name: String) -> CFTypeRef? {
        var value: CFTypeRef?
        return AXUIElementCopyAttributeValue(element, name as CFString, &value) == .success ? value : nil
    }

    private func relatedElement(_ element: AXUIElement, _ name: String) -> AXUIElement? {
        guard let value = attribute(element, name), CFGetTypeID(value) == AXUIElementGetTypeID()
        else { return nil }
        return (value as! AXUIElement)
    }
}
