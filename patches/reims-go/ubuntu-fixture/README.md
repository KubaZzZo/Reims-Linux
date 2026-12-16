# Reims-Go Ubuntu x86-64 开发驱动

保留远端分支 [KuBuzZ/feat-v0-1-vm](https://github.com/KubaZzZo/Reims-Linux/tree/5fbb11262b76f99d64c221128cadf70e4ece6e35) 的两项上游改动。包括 1bd9f21 的开发驱动、宿主设置界面、CLI 和测试，以及 5fbb112 的 QEMU machine 参数修复。版权与许可见同目录 LICENSE 和 NOTICE.md。

补丁基于独立的 Reims-Go 源码树 `84880834866b37a9e465edffaad9c136da92220b`，仅供上游开发验证。不要在 Reims-Linux 根目录应用，也不要与相邻的输出保留补丁混用。它不参与本项目默认构建，未验证当前 SDK 兼容性或 Windows 实机行为。

在上述基线的干净、独立工作树中用 `git apply --check <补丁绝对路径>` 检查，然后用 `git apply --index <补丁绝对路径>` 应用。`git write-tree` 应输出 `4f93ee656ddfdd98192ab6798721571618d39b0b`，与原分支最终源码树完全一致。

补丁 SHA-256 为 `0b7b75384e4204c6a3fe44dd79a3e556866943b7c613eb2a5feef2032d3f142a`。
