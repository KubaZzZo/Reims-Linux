# 第三轮失败候选源码档案

此目录保存独立 blit sync 回收线程的失败实验，用于核对源码和复现。候选在正式五轮中增加超过 100 ms 的间隔，Stage 2 仍未通过。候选还存在独立审查列出的错误路径缺陷，性能修复尚缺交付依据。

`worker-v3-experiment.patch` 对五个文件做 UTF-8 LF 归一化后的统一差异，三行上下文。`manifest.json` 同时记录原始输入、原始输出、归一化输入输出以及原始字节补丁摘要。复现时先核对原始输入摘要，再将五个文件 CRLF 归一化为 LF，使用 `git -c core.autocrlf=false apply --check` 和 `apply`，最后核对归一化输出摘要。

原始字节补丁、源码快照、DLL、测试、失败记录和独立审查保存在 `D:/unbuntu/evidence/reims-optimize-r3-20261212-221443`。归一化补丁验证结果为该目录的 `normalized-patch-check.json`。完整结果见本轮实验报告及主证据索引。
