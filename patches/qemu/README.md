# A1 · VirGL Fence 创建失败

`virgl-fence.patch` 只改 WINQ-EMU QEMU 的 `hw/display/virtio-gpu-virgl.c`。这是独立实验补丁，未接入运行时。创建失败时停止该 VirtIO GPU，恢复需要设备重置。包括无效上下文、环索引和临时内存不足在内，任何非零返回都触发这一策略。客体可能一直等到重置，未验证自动恢复。

## 依据

- [WINQ-EMU 596dd7dd，QEMU 11.0.0](https://github.com/cmspam/winq-emu-qemu/blob/596dd7dd79870ff9eedc260cc7c800243da0ee16/hw/display/virtio-gpu-virgl.c#L1128-L1219) 的两个创建分支仅写日志。[队列调用方](https://github.com/cmspam/winq-emu-qemu/blob/596dd7dd79870ff9eedc260cc7c800243da0ee16/hw/display/virtio-gpu.c#L1045-L1089) 把未完成的带 Fence 命令移入 `fenceq`，增加 `inflight`。没有对应的完成保证。缺少后续匹配回调时可无限等待，更大的匹配 ID 又可能把它按成功回收。仓库另一引用 `2ce303cfbbc8b0e4a7a3c66e27a094a980426d73` 的这两个 C 文件逐字节相同。未建立 Alpha10 EXE 与源码的一一构建对应。
- [固定渲染器 e80354b8](https://github.com/cmspam/winq-emu-virglrenderer/blob/e80354b8f5a0dedc62374b905a181874682659cc/src/virglrenderer.c#L420-L441) 的 legacy API 返回 0 或正 `EINVAL`、`ENOMEM`（`src/vrend/vrend_renderer.c` 11373–11423、13655）。context API 查找失败返回 `-EINVAL`，否则透传 `submit_fence`。`src/vrend/vrend_decode.c` 2122–2136 有正负两种错误，`src/proxy/proxy_context.c` 214–262 还有 `-ENOMEM` 和 `-1`。补丁按非零判错并记录原始整数。
- 创建 Fence 时可能已提交 GPU 工作。[Virtio GPU 规范](https://github.com/oasis-tcs/virtio-spec/blob/master/device-types/gpu/description.tex#L275-L296) 要求处理完毕后才返回带 Fence 的请求。[Linux 6.8](https://github.com/torvalds/linux/blob/v6.8/drivers/gpu/drm/virtio/virtgpu_vq.c#L219-L235) 对带标志的错误回复也处理 Fence ID，可能[同时通知较早的 Fence](https://github.com/torvalds/linux/blob/v6.8/drivers/gpu/drm/virtio/virtgpu_fence.c#L127-L171)。因此不伪造完成，也不直接回复 `ERR_UNSPEC`。
- [virtio_error](https://github.com/cmspam/winq-emu-qemu/blob/596dd7dd79870ff9eedc260cc7c800243da0ee16/hw/virtio/virtio.c#L4019-L4033) 标记 `broken`，协商 VERSION_1 时置 `NEEDS_RESET` 并通知配置变更。`virtio-gpu-gl.c` 64–87 已提前取出整批命令。失败项与同批尚未提交的命令用 `virtqueue_detach_element` 解除映射，置 `finished` 让原调用方释放，避免再次提交或入队。保留已有在途项及回调逻辑。

2026-12-15 对照 [QEMU v11.0.0](https://github.com/qemu/qemu/blob/v11.0.0/hw/display/virtio-gpu-virgl.c) 和当日 master（文件 SHA-256 前缀 `015f5c0e97a5`），两者仍仅记录错误。检索 QEMU GitLab 的 `virgl_renderer_create_fence`、`virgl`、`whpx` 和 WINQ-EMU 公开 issues，未找到相同修复。[#4950](https://gitlab.com/qemu-project/qemu/-/issues/4950) 涉及 D-Bus GL 阻塞后的 10 ms 轮询，[#4410](https://gitlab.com/qemu-project/qemu/-/issues/4410) 涉及 WHPX 重置后的 BIOS 卡住。检索有限。[P2 第六轮记录](../../docs/stage2-p2-fences.md) 的约 14 秒集中在 `glDeleteSync`，没有证据关联 A1。

## 离线验证

在仓库根目录使用 Python 3、Git 和 C 编译器。`SOURCE` 指向上述固定版本的未修改源码根目录。只需 `hw/display/virtio-gpu-virgl.c`、`hw/display/virtio-gpu.c` 和 `include/qemu/queue.h`，脚本校验 LF 规范化 SHA-256，在临时副本应用补丁。可用 `--cc` 指定编译器路径。

```sh
python patches/qemu/test-fence.py SOURCE --baseline
python patches/qemu/test-fence.py SOURCE
```

Windows x64、Python 3.12、TinyCC 0.9.27 实测，`VIRGL_VERSION_MAJOR` 分别设为 1 和 0。原版均退出 1，先有一项在途，注入 context `-EINVAL` 或 legacy `ENOMEM` 后变成两项，模拟更大 ID 的回调使失败项收到一次成功回复。补丁版均退出 0，10 个用例通过，失败时保持一项在途，失败项回复数为零。另验源码漂移拒绝以及 LF 副本正向、逆向应用逐字节还原。

测试编译实际队列函数、QTAILQ、VirGL 分发前后逻辑与同步回调。以替身模拟操作码、渲染器、设备错误、描述符和回复，计数代表调用次数。未构建完整 QEMU，未覆盖真实 GPU、异步 BH、客体重置或 WHPX 运行。
