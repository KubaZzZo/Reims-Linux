# Windows H.264 short-format 与组合构建

固定 virglrenderer `e80354b8f5a0dedc62374b905a181874682659cc`。`h264-short-config.patch`
保留历史已验证修复：宿主提交 `DXVA_Slice_H264_Short`，H.264 解码器必须枚举并选择
`ConfigBitstreamRaw=2`、`DXVA_NoEncrypt` 的配置，不能假设厂商的第 0 项总是 short 格式。
没有合适配置时明确失败；HEVC 等其它 codec 保留既有配置行为。

`manifest.json` 固定补丁及修改前后源文件 SHA-256。`windows-build-support.patch` 补齐
LLVM MinGW 严格原型和 QEMU 所需 DLL 导出（包括两个 DXGI GUID 数据符号），不改变调度或
呈现策略。实际编译时沿用了历史 CRLF `.def`，manifest 同时记录该构建字节摘要和新补丁应用后
的 LF 摘要；不将两者宣称为逐字节相同。Vulkan Windows 头取自官方 `v1.4.343`，摘要列在清单。

## 测试与构建

在 Linux/WSL 独立 checkout 应用两个补丁。真实选择函数测试使用编译器和 ASan/UBSan：

```bash
python3 patches/virglrenderer/test-config.py \
  --source /absolute/checkout/src/vrend/virgl_video_win32.c \
  --temp-root /absolute/task-output/tests --mutation-check
```

覆盖 NVIDIA Raw=1 在前、Intel Raw=2 在前、加密条目、API 错误、空配置、没有 short 配置及
HEVC 回归，共十项；故意恢复第 0 项行为必须被测试拒绝。此测试校验真实补丁函数，不证明
驱动实现或真实 GPU 的解码输出。

组合 DLL 必须启用 `venus=true`、`vulkan-dload=true`、`video=true`，不能复用历史
`venus=false` 的 H.264 DLL。准备固定源码、LLVM MinGW、Meson、Ninja 和 epoxy Windows sysroot，
并下载 manifest 中匹配摘要的 Vulkan Windows 头：

```bash
export REIMS_VIRGL_CROSS_FILE=/absolute/windows-cross.ini
bash patches/virglrenderer/build-isolated.sh \
  /absolute/clean-pinned-checkout /absolute/new-output /absolute/vulkan_win32.h
```

构建脚本拒绝脏源码和已存在输出，校验并应用补丁，运行选择函数测试，生成独立 DLL 和
build-manifest。它不安装 DLL、不启动虚拟机、不修改稳定运行时。交付脚本已在新的固定版本
Linux checkout 完整构建成功，补丁应用、源码摘要及选择函数回归通过。该干净重建 DLL 为
`fb5744648df072238a0ebd6480e96ceb1329bdec2867a3d195e0626fb1d235e0`，大小 3,381,248 字节，
尚未再次做客体实测。它与下方实测产物摘要不同，不宣称跨构建上下文字节可重现。
每个新产物仍须核对 QEMU 实际导入符号，再做无磁盘加载和客体图形/视频验证。

## 当前实机边界

本轮组合 DLL SHA-256：`4e6a97d98ebdf3809d204dfd58ed92f982141adaf942e168559e1dc6e2fa4d59`。
它只放入独立受控运行时，原 DLL 保存在该目录的 fallback 中；稳定 Alpha10 未替换。
同一运行时配合 OVMF 缓存补丁，已验证 NVIDIA Venus 可见输出、Intel VirGL 浏览器，以及
Mesa 26.0.3/FFmpeg 8.0.1 的 Intel VA-API H.264/HEVC 三组共 300 帧与软解逐帧一致。
第二次受控冷启动完成 NVIDIA 三轮呈现和两份持久文件摘要验证。

本轮 D3D11 默认选择 Intel。**NVIDIA VA-API 在此组合 DLL 中仍未实测**，不能拿历史
关闭 Venus 的 NVIDIA H.264 测试替代。浏览器视频零拷贝、NV12 回读及物理播放 FPS 也未验收。
客体的 Mesa/FFmpeg 仅在独立测试进程装载，没有替换系统 Mesa。`WINQ_VAAPI=1` 仅注入本次
隔离启动环境，没有新增自动开启选项。

原始构建、API、逐帧摘要、图片和失败记录见[当前诊断报告](../../docs/stage2-frame-pacing-2026-12-11.md)
及其证据索引。P2 桌面长帧仍在，此补丁不承诺修复帧节奏。
