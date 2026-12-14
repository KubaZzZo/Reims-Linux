# XRGB 构建离线追溯

`verify-xrgb-build.py` 检查本轮 `e80354b8f5a0dedc62374b905a181874682659cc`
Windows/Venus/video 源码及 XRGB 补丁
`82e8e4cc4f36a99000ecabd431406c2b9c73bdb3ad7a7e4103f9569e0424d549`。
策略从脚本同目录的 `manifest.json` 和 `xrgb-blit-manifest.json` 加载。
随脚本保存的 XRGB 补丁和清单复制自本轮已审阅版本，没有改写其内容。

输入必须是停止写入的隔离源码树、对应 Meson build、原始 cross 文件、独立 Vulkan
headers overlay、待交付 DLL，以及尚不存在的 JSON 输出路径。Python 需要 3.12 或更新版本。
Git 和 Ninja 应来自调用者信任的安装。Ninja 需要支持 `-t inputs -E`。
脚本只调用 Git 读取命令、Ninja metadata tools 和版本命令，不运行 Meson、编译器、
构建规则、DLL、虚拟机或网络请求。

应在能够原样访问 Meson 和 Ninja 记录路径的构建环境中运行。例如 Linux 构建目录里的
`/home/...` 和 `/mnt/d/...` 路径必须在执行环境中有效。脚本不启动 WSL，不把 Windows
映射路径冒充原始 Linux 构建目录，也不执行 cross 文件里的命令。

```sh
python3 patches/virglrenderer/verify-xrgb-build.py \
  --source /absolute/isolated/candidate-src \
  --build /absolute/isolated/candidate-build \
  --cross /absolute/isolated/windows-cross.ini \
  --headers /absolute/isolated/headers \
  --dll /absolute/output/libvirglrenderer-1.dll \
  --output /absolute/output/xrgb-build-verification-new.json
```

可用 `--git` 和 `--ninja` 显式指定可执行文件。输出父目录须已存在。
已有输出，包括悬空链接，会在检查前被拒绝。最终写入采用 exclusive create，
也拒绝检查期间被其他进程创建的同名文件。失败时退出码为 1，不会覆盖已有清单。
应将输出放在源码、headers 和构建输入以外的独立目录。

校验涵盖以下内容。

- Git HEAD、三个补丁的字节摘要和所有固定提交文件。脚本在内存中应用期望补丁，
  对实际生产源码逐字节摘要比对，拒绝额外文件和未声明源码修改。`.git` 元数据不计入源码。
  历史 H.264 修改前摘要来自 CRLF checkout，明确兼容这一 preimage。
  仅 `probe-exports.def` 允许旧清单已记录的 CRLF 构建字节，其余实际修改后文件须精确匹配。
- Windows x86_64、Venus、Vulkan dynamic load、video、EGL、关闭 tests 和 tracing，
  以及生成的 `config.h`。从 `cmd_line.txt` 核对原始 cross 文件路径。
- 编译数据库实际包含 renderer 和 Windows video 源码，使用记录的 C 编译器和指定
  headers。拒绝诊断宏、诊断 DLL marker 和 response-file 编译命令。
  源码精确匹配同时排除额外的 blit/fence 诊断源码补丁。
- Vulkan Windows 头匹配固定摘要，其余 Vulkan overlay 逐项匹配固定源码中的头文件。
  headers 目录须正好包含这些文件，额外头文件也被拒绝。
- `ninja -t inputs -E` 和 `ninja -t deps` 的实际依赖，所有编译对象须有完整 VALID
  依赖记录，依赖文件不得新于对象，对象和输入不得新于 build/src DLL。
  该检查使用文件时间戳，只用于发现常见过期构建。
- 输入 DLL 与 `build/src/libvirglrenderer-1.dll` 的大小和摘要一致，具有 x86_64 PE DLL
  头及本轮 XRGB marker。不会加载 DLL。

清单保留所有固定源码、headers、cross 文件、Meson 配置、Ninja 输入及依赖文件摘要，
原始 Ninja 依赖文本、Meson dependency 版本、targets，以及配置时记录的 Meson/C 编译器
版本。Git/Ninja/Python 版本记录的是本次校验进程。也保留脚本、策略及补丁本身摘要。
清单包含本地绝对路径，按本地构建证据保管，提交或分享前自行核对内容。

SHA-256 一致性不能证明没有恶意代码，也不能证明可信构建链或二进制确由这些字节编译。
外部依赖被记录，没有独立认证。脚本不读取私钥、凭证或环境变量内容，不扫描 Git 配置和
Git 对象以外的宿主目录，但会读取 Ninja 明确列出的编译头文件和链接输入。
调用者应使用本轮构建目录，保持所有输入静止。脚本不会给出 GPU、像素正确性、性能或
虚拟机验收结论，输出始终标记 `hardwareValidated=false`。

轻量测试使用临时合成输入，不启动编译器或真实 DLL。

```sh
python3 patches/virglrenderer/test-verify-xrgb-build.py -v
```

实际候选 DLL 的完整校验由调用者在构建环境执行。脚本开发验证不继承其他产物的
硬件通过结论，也不替换稳定运行时。XRGB 路径仍需启动时显式设置 `REIMS_XRGB_BLIT=1`。
