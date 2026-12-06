# Codex Quota

在 Windows 版 Codex 的模型按钮左侧显示 5 小时和每周剩余额度。程序每 5 秒通过 Windows UI Automation 读取本机 `Usage` 按钮的百分比，空缺数据以 `--` 显示。

当前源码在空间足够时也会显示两档重置时间，例如 `5-hour · 23% 01:20 -- Weekly · 89% 12/08 18:37`。时间来自今天和昨天的本机 Codex Desktop 会话日志。时间缺失、过期或近期日志账号来源有冲突时显示 `--`。

## 使用

1. 在 GitHub Releases 下载 `codex-quota-v1.0.0-windows-x64.zip`，解压整个 ZIP。公开下载包可显示百分比。要使用这里的重置时间改动，请从下方的源码构建。
2. 打开已登录的 Codex 桌面端，让输入框可见。
3. 双击 `launch.cmd`。请保留旁边的 `dist` 目录。

需要 Windows 11 x64、系统自带的 .NET Framework、可用的 Windows OCR 语言和英文 `Usage` 按钮。程序读取按钮已有的文字，定位时仅处理底栏像素。额度条不会点击按钮、启动 CLI 或向 ChatGPT 发送请求。

## 从源码构建

安装 Go 1.24 或以上版本，在项目目录运行 `.\build-native.ps1`。构建脚本使用 Windows 自带的 C# 编译器，将两个可执行文件输出到 `dist`。可以通过 `-Go` 参数指定本机 `go.exe` 的路径。

## 验证

在 `native` 目录运行 `go test .` 和 `go vet .`。启动额度条后，可从项目目录运行以下命令，在屏幕上核对两档额度和模型按钮的位置。

```powershell
powershell.exe -NoProfile -STA -ExecutionPolicy RemoteSigned -File .\composer-quota.ps1 -Verify
```
