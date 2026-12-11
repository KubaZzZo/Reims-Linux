# Reims-Go VM 原始输出补丁

此补丁针对 `github.com/Nwflower/reims-go` 的固定版本
`v0.2.16-alpha.1.0.20261207000134-f080c634b995`，对应提交 `f080c634b995`。
原宿主的 `SpawnManagedVMProcessWithRef` 未连接 QEMU stdout/stderr，并丢弃
`cmd.Wait()` 的错误；QEMU 的 `-D` 日志无法替代这两路输出。

补丁在每次启动时建立独立目录，保存原始 stdout/stderr、`launch.json` 和
`exit.json`，将非零退出记录到审计日志，并通过向后兼容的 `log_dir` 字段向插件返回目录。
Job 所有权及原有进程生命周期保持原行为。日志内容不构成自动恢复授权。

每路输出轮转为最多四段，每段 2 MiB；每次启动两路合计最多 16 MiB。
每插件最多保留 32 个启动目录，达到预算后在创建子进程前拒绝新启动，提示先归档。
该策略保留旧故障证据，不自动删除启动目录。元数据有少量额外开销。
写盘失败后仍持续排空进程输出，关闭时报告存储错误，避免反压阻塞虚拟机。

`manifest.json` 保存补丁摘要，以及每个目标文件应用前后的 SHA256。
在独立、干净的固定版本源码目录应用，先检查再修改：

```powershell
git -c core.autocrlf=false apply --check C:/path/to/Reims-Linux/patches/reims-go/retain-vm-output.patch
git -c core.autocrlf=false apply C:/path/to/Reims-Linux/patches/reims-go/retain-vm-output.patch
go test ./internal/plugin ./pkg/pluginsdk ./pkg/pluginproto -count=1
```

2026-12-11 在干净副本应用补丁，八个目标文件的 SHA256 全部与 manifest 一致。
摘要按 LF 原始字节计算，应用时应使用上面的单次 `core.autocrlf=false`，无需修改全局设置。
隔离源码测试覆盖轮转、预算、写盘失败后排空、真实子进程输出及非零退出。
真实固定版 QEMU 的无磁盘参数错误也保留了原始 stderr 和退出码。
Reims-Linux 的宿主集成测试使用合成运行时验证插件契约，不代表真实客体图形验收。
本补丁尚未部署到生产宿主；现有安装、Go module cache 和稳定运行时均未替换。
后续在隔离工具中通过同一 Broker 启动真实客体，完整启动和正常关机的输出归属、PID 与 exit0
已核对，见[冷启动复验](../../docs/stage2-cold-validation-2026-12-11.md)。
该工具直接调用 Broker，生产 L3 插件路径和部署仍应单独验证，再考虑合入上游。

本地证据：`.debug/runs/broker-full-tests.log`、`.debug/runs/host-plugin-integration.log`、
`.debug/runs/broker-patch-application-check.json`。整体诊断见
[Stage 2 诊断记录](../../docs/stage2-diagnostic-2026-12-11.md)。
