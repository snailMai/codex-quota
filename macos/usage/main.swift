import AppKit

// 统计窗口退出时一并释放 SwiftUI、Charts 和统计数据库的工作集。
final class AnalysisDelegate: NSObject, NSApplicationDelegate {
    private let window = UsageWindow()

    func applicationDidFinishLaunching(_ notification: Notification) {
        let menu = NSMenu()
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: "关闭用量分析", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        let mainItem = NSMenuItem()
        menu.addItem(mainItem)
        mainItem.submenu = appMenu
        let edit = NSMenu(title: "编辑")
        edit.addItem(withTitle: "剪切", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: "复制", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: "粘贴", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: "全选", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        let editItem = NSMenuItem()
        menu.addItem(editItem)
        editItem.submenu = edit
        NSApp.mainMenu = menu
        window.show()
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
}

let application = NSApplication.shared
let delegate = AnalysisDelegate()
application.delegate = delegate
application.setActivationPolicy(.regular)
application.run()
