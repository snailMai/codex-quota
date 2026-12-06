# Codex Quota

在 Codex 桌面端的模型按钮左侧显示 5 小时和每周剩余额度。额度来自桌面端的本机界面数据，缺失数据以 `--` 显示。

## macOS

适用于 Apple 芯片和 macOS 14 或更新版本，显示 `5-hour`、`Weekly` 的剩余百分比和本地重置时间。

### 下载安装

1. 下载并打开 [macOS arm64 v1.1.1 DMG](https://github.com/snailMai/codex-quota/releases/download/v1.1.1/codex-quota-v1.1.1-macos-arm64.dmg)，将 `Codex Quota.app` 拖到窗口里的「应用程序」。
2. 打开应用。下载包使用临时签名，尚未通过 Apple 公证。若 macOS 提示无法验证请核对发布来源和 SHA-256，再按 [Apple 的打开步骤](https://support.apple.com/zh-cn/102445) 操作。
3. 保持 Codex 桌面端运行。额度条每 5 秒检查本机额度记录，弹层关闭时也会更新。切回 Codex 主会话，模型按钮左侧单行显示两档额度和重置时间。切到其他应用或空间不足时，浮条隐藏，菜单栏仍可查看读数。
4. 自动定位可从菜单栏选择「启用辅助功能…」。若要使用截图定位回退或读取打开的额度弹层，可选择「启用屏幕读取…」。如果系统要求重启应用，选择「退出并重新打开」。

自动刷新使用今天和昨天的本机额度记录。日志账号来源不一致时忽略日志读数，过了重置时间也会丢弃对应窗口的旧百分比。其他设备上的变化要等本机 Codex 写入新记录后才会反映。

如果自动定位没有找到模型按钮，可打开菜单栏的「定位模型按钮左侧…」。点「开始定位」，切回 Codex，8 秒内将鼠标移到模型按钮左边缘并保持不动。校准随同尺寸窗口移动，窗口改尺寸后会重新尝试自动定位。

### 从源码构建

安装 Xcode Command Line Tools 后，在仓库目录运行以下命令。

```bash
./macos/build.sh
open "dist/Codex Quota.app"
```

本地构建会优先使用登录钥匙串里的 `Codex Quota Local Signing`。也可以用 `CODEX_QUOTA_SIGNING_IDENTITY` 指定本机代码签名身份。第一次从临时签名换到固定证书时，需要为新签名的应用重新授权。以后构建使用同一个证书和应用标识。

未配置证书的首次构建使用临时签名，重新构建后 macOS 可能要求重新授予屏幕录制和辅助功能权限。如果开关已开启但程序仍提示权限，可在对应权限列表移除旧条目并添加当前构建。

Mac 版优先读取辅助功能公开的额度描述和本机会话记录。两档百分比都可读时，鼠标经过圆环不会触发截图。当前源码先尝试辅助功能定位，再使用保存的校准或截图回退。需要读取弹层或重新识别工具栏时，主程序采集区域画面，由应用内的短时 Vision 进程识别，完成后退出。底部裁切定位失败时可以限频回退到单个窗口截图，再在内存里裁切。截图和识别全文均不落盘。运行单元检查和查看状态日志的命令如下。

```bash
./macos/test.sh
/usr/bin/log show --last 10m --style compact --predicate 'subsystem == "com.snailmai.codex-quota"'
```

日志记录权限、额度读取和定位状态，不记录额度数字或会话正文。

## Windows 使用

程序每 5 秒通过 Windows UI Automation 读取本机 `Usage` 按钮的百分比，空缺数据以 `--` 显示。

当前源码在空间足够时也会显示两档重置时间，例如 `5-hour · 23% 01:20 -- Weekly · 89% 12/08 18:37`。时间来自今天和昨天的本机 Codex Desktop 会话日志。时间缺失、过期或近期日志账号来源有冲突时显示 `--`。

1. 下载 [Windows x64 v1.0.1 ZIP](https://github.com/snailMai/codex-quota/releases/download/v1.0.1/codex-quota-v1.0.1-windows-x64.zip)，解压整个文件包。
2. 打开已登录的 Codex 桌面端，让输入框可见。
3. 双击 `launch.cmd`。请保留旁边的 `dist` 目录。

需要 Windows 11 x64、系统自带的 .NET Framework、可用的 Windows OCR 语言和英文 `Usage` 按钮。程序读取按钮已有的文字，定位时仅处理底栏像素。额度条不会点击按钮、启动 CLI 或向 ChatGPT 发送请求。

### 从源码构建

安装 Go 1.24 或以上版本，在项目目录运行 `.\build-native.ps1`。构建脚本使用 Windows 自带的 C# 编译器，将两个可执行文件输出到 `dist`。可以通过 `-Go` 参数指定本机 `go.exe` 的路径。

### 验证

在 `native` 目录运行 `go test .` 和 `go vet .`。启动额度条后，可从项目目录运行以下命令，在屏幕上核对两档额度和模型按钮的位置。

```powershell
powershell.exe -NoProfile -STA -ExecutionPolicy RemoteSigned -File .\composer-quota.ps1 -Verify
```
