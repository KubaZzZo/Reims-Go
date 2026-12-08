# 运行 ARM macOS 实验版

ARM 实验运行时通过 QEMU/WHPX 和 Stambha 在 Windows x86-64 上运行 ARM macOS。使用同一预览配套的 Reims-Go 客户端和 `stambha-hosted` 运行时包。运行时可以和现有 Intel macOS 运行时共存。

## 准备

- Windows x86-64 主机，启用 Windows 虚拟机监控程序平台（WHPX），安装支持 Vulkan 的显卡驱动。
- 手动创建时，准备一套你自己的 Stambha 启动介质和与之匹配的 ARM macOS 虚拟磁盘。启动目录至少包含 `EFI/stela/stela.cfg`，其中的磁盘分区标识须与虚拟磁盘一致。从目录启动时，客户端在 VM 的独立引导目录中放入运行时自带的 Stambha EFI。
- 为每台运行中的虚拟机准备独立可写副本或 QCOW2 写入层。来宾写入保存在该磁盘文件中。运行时包内提供启动程序、固件和显卡组件，系统文件由用户自行准备。

macOS 27.2.1 的实验配置使用 8 个 vCPU 和 16 GiB 内存。首次登录后，系统索引和缓存初始化会影响交互速度。

## 从 IPSW 安装

导入带 IPSW 安装工具的 ARM64 运行时后，在新建虚拟机中选择「macOS ARM64（预览）」，再选择「IPSW 安装镜像」。可以选择本地的 macOS 27.2.1（26B131）IPSW，也可以下载后点击「使用」。

创建时，客户端在数据目录内准备安装介质和独立的空白系统盘。准备过程需要连接 Apple 的签名服务，并需要至少 86 GiB 的额外可用空间。建议把数据目录放在 SSD 上。

创建完成后启动虚拟机，安装进度可以在串口日志里查看。安装结束且虚拟机停止后，客户端会保留同一块虚拟磁盘并切换到已安装的启动目录，不会重跑安装器。安装未完成时，客户端会保留日志和虚拟磁盘。

默认安装执行标准恢复流程，若 Apple 拒绝 FDR 设备配置会直接报错。排障验证时，可在新建虚拟机时勾选「实验性开发恢复模式（无 Apple FDR 设备配置）」，或在 `vm create` 中同时指定 `--restore-ipsw` 与 `--development-restore`。该模式使用 Apple 签名的启动文件，恢复完成时仍缺少 Apple FDR 设备配置。恢复结束且虚拟机停止后，点击「启动」从原来的磁盘开机。如果 Stela 在首次开机时准备显卡组件并请求重启，等虚拟机停止后再点一次「启动」，继续进入 macOS 设置助理。

## 启动

在运行时页面导入 ARM64 预览包。它以 `stambha-hosted` 类型单独安装。Intel 虚拟机继续绑定选中的 x86-64 运行时，ARM 虚拟机自动使用已安装且兼容的 ARM64 运行时。

新建虚拟机时选择「macOS ARM64（预览）」。可从 Apple 下载 macOS 27.2.1 恢复镜像，下载支持暂停和续传，文件保存到数据目录的 `images/arm64`，完成后核对 SHA-256。手动创建时，填写准备好的启动目录及对应的可写磁盘路径后即可创建和启动。GPU 加速窗口由运行时打开。

也可在 PowerShell 中操作。将示例路径替换成自己的文件位置。

```powershell
.\reims-go.exe runtime install .\reims-stambha-runtime-win-x64-stambha-arm64-preview.2.tar.zst
.\reims-go.exe vm create --driver builtin.driver.stambha --boot-volume .\arm-boot --disk .\arm-system.qcow2 --cpus 8 --memory 16G arm-macos
.\reims-go.exe vm start --driver builtin.driver.stambha arm-macos
.\reims-go.exe vm stop --driver builtin.driver.stambha arm-macos
```

如果配置使用原始安装介质，可以用 `--usb-image` 指定文件。原始介质须预先包含与托管 Reims vGPU 相容的 Stambha EFI。首次从 IPSW 制作 ARM 安装介质仍是独立流程。

客户端的「关机」会请求 macOS 正常退出。在桌面上，macOS 可以提示保存工作。在登录窗口，客户端通过 Windows OCR 识别电源菜单中的「关机」，目前支持英语、简体中文和繁体中文菜单。若提示无法识别，请在虚拟机中手动选择「关机」。只在来宾无响应时使用强制停止。
