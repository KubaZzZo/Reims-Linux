# Stage 2：NVIDIA Venus 缓存冲突的固件修复验证

本轮已在固定 EDK2 `4dfdca63a93497203f197ec98ba20e2327e4afe4` 上实现并构建一个隔离 OVMF 修复，针对 NVIDIA Venus 回读超时。打开固件 opt-in 后，同一原系统盘的最终固件冷启动在 X11、原生 Wayland 下均完成 NVIDIA 与 Intel 的多轮 180 帧 Vulkan 呈现测试；四组持续画面截图经人工检查均为正确且无遮挡的旋转立方体。关闭开关时 NVIDIA 再现约 25 秒超时。修复**尚未部署到稳定运行时，也尚未集成到 Reims-Linux 默认启动路径**。

完整机器可读证据、原始日志和截图路径列在[证据索引](evidence/stage2-firmware-cache-20261211.json)。测试使用唯一现有 Ubuntu 系统盘和原 UEFI VARS；没有复制系统盘、更新驱动、调整宿主全局 GPU 偏好或替换稳定运行时。

## 症状与复现

宿主为 Windows 11、NVIDIA RTX 4050 Laptop 与 Intel Iris Xe、WHPX、WINQ-EMU Alpha10/QEMU 11.0.0；来宾 Ubuntu 24.04、Mesa 25.2.8，显示分辨率 1920×1080。当前 RTX 驱动实测为 `32.0.16.2147`、Vulkan `621.47`；未按历史环境的 532.10 更新驱动。虚拟机为 4 vCPU、8 GiB RAM、原 80 GiB QCOW2，VirtIO-GPU blob hostmem 4 GiB、Venus 启用。

在原有 guest MTRR 中，`reg01` 为 `0x800000000` 起的 32 GiB UC 区域；VirtIO-GPU shared-memory capability 指向的 BAR4 恰从 `0x800000000` 起、长度 4 GiB。执行以下 NVIDIA X11 和原生 Wayland 负载时会在约 25 秒超时：

```text
vkcube[-wayland] --gpu_number <NVIDIA index> --c 180 --width 960 --height 540
```

每次都以测试程序自身打印的厂商/设备型号确认索引。修复前 X11 一次为 25.216 秒超时，Wayland 一次为 25.019 秒超时；Intel 对照完成。切换到 Windows 原生 NVIDIA 设备枚举顺序会变，不能固定假设它永远是 GPU0。最终可见性脚本自动试探索引并要求所选设备字符串与期望厂商匹配。

## 根因与证据

1. 固定 EDK2 的 `MdeModulePkg/Bus/Pci/PciHostBridgeDxe/PciHostBridge.c` 对 PCI MMIO aperture 设置 UC。Linux 初始 MTRR 将 `0x800000000` 到 `0x1000000000` 整体标为 UC，覆盖了上述 GPU blob BAR。
2. pinned EDK2 的 `PciBusDxe/PciEnumeratorSupport.c:PciParseBar` 将 64 位 BAR 合成单个内部资源条目，故 PCI 配置空间 BAR4 并不等于 `GetBarAttributes` 资源索引4。固件日志确认真实 BAR4 位于资源条目3；按 BAR4 直接调用返回 `EFI_UNSUPPORTED`。
3. `MdeModulePkg/Core/Dxe/Gcd/Gcd.c` 先验证并更新 GCD 缓存能力，再调用 CPU Arch Protocol；`UefiCpuPkg/CpuDxe/CpuDxe.c:CpuSetMemoryAttributes` 将缓存类型传给 `MtrrSetMemoryAttribute`。因此在固件设备枚举阶段修正单个 shared BAR，比客体启动后改 MTRR 更早也更易复现。
4. Mesa 25.2.8 `src/virtio/vulkan/vn_wsi.c:vn_wsi_init` 对 NVIDIA proprietary 驱动设置 `sw_device` 呈现路径，需要 CPU 读取图像。早先隔离客体探针的约 2 MiB cached read 由数百毫秒降至亚毫秒量级，与 MTRR 覆盖冲突一致。这不是已证明的 Vulkan Fence 死锁。

反证与对照：Wayland 切换本身不能绕过原布局超时；临时将 guest UC 覆盖区域安全拆分、仅排除 shared BAR 后，Wayland NVIDIA 三轮由超时变为 3.54–3.60 秒完成。最终固件开关关闭时，X11 NVIDIA 再次 25.216 秒超时；同一最终固件打开开关后 NVIDIA/Intel 均通过。最终固件日志显示资源描述符精确匹配和 `SetMemorySpaceAttributes` 成功；Linux 的 MTRR 布局变为只在 BAR 外的高地址分段保留 UC。

WINQ-EMU Alpha10 的 [README](https://github.com/cmspam/winq-emu-qemu) 已记载 IA32_PAT 同步、WHPX exit loop 截止及大页 pin 等修复。本轮没有把已有 PAT 改动重复当成新修复。已核对固定 EDK2 及当前 PCI aperture 设置源码，并作了有限的公开检索；尚未确认对应本轮 whole-BAR UC 覆盖问题的现成 Issue/PR 修复，未完成上游所有 Issue/PR 的逐项检查。

固定源码依据包括 [PciHostBridge.c](https://github.com/tianocore/edk2/blob/4dfdca63a93497203f197ec98ba20e2327e4afe4/MdeModulePkg/Bus/Pci/PciHostBridgeDxe/PciHostBridge.c)、[PciEnumeratorSupport.c](https://github.com/tianocore/edk2/blob/4dfdca63a93497203f197ec98ba20e2327e4afe4/MdeModulePkg/Bus/Pci/PciBusDxe/PciEnumeratorSupport.c) 和 [CpuDxe.c](https://github.com/tianocore/edk2/blob/4dfdca63a93497203f197ec98ba20e2327e4afe4/UefiCpuPkg/CpuDxe/CpuDxe.c)。

## 代码修改

可审阅补丁位于 [`patches/edk2/virtio-gpu-shmem-cache.patch`](../patches/edk2/virtio-gpu-shmem-cache.patch)。它仅修改 pinned `OvmfPkg/QemuVideoDxe`：

- 从 fw_cfg 接受显式单字节 opt-in；没有该开关时原固件行为不变。
- 只验证 VirtIO GPU 的 PCI shared-memory capability type 8/id 1，识别实际 whole BAR 地址/长度，拒绝未对齐、非 prefetchable、索引落到前一个 64 位 BAR 高半部等输入。
- 遍历固件压缩后的 BAR resource 条目，按 descriptor、prefetchable 标志、基址、完整长度和零 translation 精确匹配，不硬编码资源索引。
- 校验 GCD MMIO 区域完整覆盖目标 BAR，只添加该 BAR 的 WB 能力并设置 WB，保留其余 attribute bits。
- 若属性设置失败，尝试恢复 CPU MTRR 与 GCD attributes，成功后才撤销临时 WB capability；两阶段恢复失败都显式记录。
- 写入 DEBUG 阶段日志和最终 EFI_STATUS；调用在 GOP 设备启动后执行，日志确认只对 virtio-vga 的 shared BAR 生效。

补丁清单及五个文件摘要见 [`patches/edk2/manifest.json`](../patches/edk2/manifest.json)。`patches/edk2/README.md` 记录局限、源码位置和用法；`patches/edk2/build-isolated.sh` 提供固定 commit、无关改动拒绝、回归测试及 OVMF DEBUG 构建入口。

真实源码回归：

```bash
python3 patches/edk2/tests/run.py --mutation-check
```

16 项 shared BAR 解析用例与 23 项缓存策略用例通过；ASan/UBSan 无诊断。测试还注入了“将 PCI BAR4 当作资源索引4”和“丢失 CPU 回滚”两个缺陷，两者都被回归测试拒绝。补丁在全新的临时 Git 目录应用，五个目标文件 SHA256 全部与 manifest 一致。固定 EDK2 WSL X64 GCC5 DEBUG build 成功；最终 `OVMF_CODE.fd` 3,653,632 字节。补丁没有依赖测试钩子，但协议 doubles 只覆盖所测试的 C 分支，实机冷启动补足了行为验证。

## 实机结果

最终固件启用 opt-in 后，X11 与原生 Wayland 两次冷启动各三轮 180 帧结果：

| 模式 | NVIDIA RTX 4050 | Intel Iris Xe |
| --- | --- | --- |
| X11 第1轮 | 3.243 秒，退出0 | 2.183 秒，退出0 |
| X11 第2轮 | 2.353 秒，退出0 | 1.849 秒，退出0 |
| X11 第3轮 | 2.322 秒，退出0 | 2.062 秒，退出0 |
| 原生 Wayland 第1轮 | 3.370 秒，退出0 | 4.268 秒，退出0 |
| 原生 Wayland 第2轮 | 3.826 秒，退出0 | 3.219 秒，退出0 |
| 原生 Wayland 第3轮 | 3.636 秒，退出0 | 3.178 秒，退出0 |

每一轮都从 `vkcube` 实际设备选择文本确认厂商/型号。最终 X11 NVIDIA、Intel 的 cache readback 与 X11 present API 探针均完成 180 帧，exit0；NVIDIA 完整原始 API 序列与 `passed` 事件保留在 evidence index 指向的 log。

另在同一最终固件及客体下执行设置了 60,000 帧上限的持续可见性探针，在 X11 和原生 Wayland 中对每张显卡截取两张仍存活进程的画面，随后结束探针自身。四组首张截图和 X11 两组第二张截图已人工检查：立方体无遮挡，X11 两卡第二张姿态均改变；Wayland 第二张原图也保留供复核。这是可见呈现证据，不是完成 60,000 帧或物理 FPS 测量。

最终固件关闭 opt-in 的同盘 X11 对照：NVIDIA 25.216 秒截止，Intel 退出0。早前原固件 Wayland 对照也复现 NVIDIA 25.019 秒截止。每次超时时只终止该次测试创建的 `vkcube`，从不杀 QEMU、桌面或 guest service。早期几次只拍到壁纸或锁屏、进程 stderr 显卡判断失效的记录保留在原始证据，但不计通过；最终可见性结果覆盖这些早期错误采集。

## 全仓检查、恢复及交付状态

本轮最终仓库在 Go 1.26 下通过 `go test -count=1 -timeout=5m -v ./...`、`go vet ./...`、`go build ./...`。宿主集成使用隔离补丁宿主及合成 fixture，通过并保留了其范围说明。项目既有 Python 测试及新增 Vulkan 设备身份测试共 16 项通过，EDK2 39 项回归及两项 mutation check 通过。测试日志：`.debug/runs/stage2-firmware-final-check.log`。

新增 `build-isolated.sh` 另在全新 Git checkout 的固定 EDK2 上完整执行，BaseTools 303 项测试通过并生成固件与 `build-manifest.json`。最初的验证包装脚本末尾 CRLF 导致输出目录带回车，保留原日志；改为 LF 后在精确新路径成功重跑。实机冷启动 CODE SHA256 为 `520b0d6bbdd2d238954ca73aa720edc3878311a88d7ebd8a27f468954d2c3ba9`；干净重建的 CODE SHA256 为 `cbda02e91648873fbe27a2980276142f10ee0875de437b05f99f4c1932b21f67`。五个补丁源码文件摘要一致，产物大小一致，但未将不同构建目录、编译上下文和时间信息下的输出当成逐字节可重现或再次实机验收。

每次冷启动均使用同一原系统盘及存量 UEFI VARS。Wayland 临时 GDM/AccountsService 设置在最后 VM 正常关机前，按保存 SHA256 的原始字节恢复并验证；没有用新 `OVMF_VARS.fd` 覆盖用户 VARS。结束检查确认没有 QEMU 进程、租约为空、准备锁不存在、稳定 runtime 的 QEMU 与 CODE 固件摘要保持原值；`qemu-img check --output=json` 显示 `check-errors=0`。最后 Broker exit code 为0，driver.json SHA256 与启动前一致。状态快照在 evidence index 的 `final_state` 引用文件。

| 交付项 | 状态 |
| --- | --- |
| P0 原始日志 Broker 改动 | 前一轮已在 `patches/reims-go/`，本轮完整检查通过 |
| P1 NVIDIA Venus 缓存根因 | 根因有实机对照；隔离固件补丁已实现/构建/X11及Wayland验证；未部署 |
| P2 桌面卡顿、长尾帧 | 未修复。本补丁没有性能承诺，也没有把 vkcube 完成用时当 FPS |
| P3 动态分辨率 | 未处理 |
| P4 输入到光子延迟 | 未处理 |
| P5 运行时 GPU 设备丢失恢复 | 未做真实设备重置或 QEMU 强杀测试 |
| P6 WHPX 冷启动稳定性 | 12 次启动记录中 11 次有正常 exit0；1 次用户中断后进程消失、缺少退出元数据，不能计正常关机；未穷举长期故障模式 |
| Commit | 本报告、补丁、测试和证据索引一并本地提交；不推送、不部署 |

本补丁目前仍是显式 opt-in 的 OVMF 改动。默认启动集成、更多虚拟 GPU/固件组合、长时稳定性、休眠恢复，以及 P2 ETW/perf/compositor 关联仍需下一阶段处理。客体多次枚举出相同 UUID 的多个 Intel Venus 条目，并有一次此前 NVIDIA 索引变为 Intel 的记录；已保留并以设备身份检查拒绝误报，但条目重复和变化的原因尚未定位。
