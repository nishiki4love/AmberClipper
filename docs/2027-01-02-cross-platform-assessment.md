# 2027-01-02 · 跨平台适配评估（Windows 11、Linux X11、Linux Wayland）

本文只做评估，没有改动任何代码。结论所依据的版本是 MyGo `v1.0.0-beta.19`、Go `1.27.5`，仓库状态为 2027-01-02 03:11 至 03:15 的工作区（含未提交改动）。

**依据标记**，用来区分事实与判断：

| 标记 | 含义 |
|---|---|
| 【仓库】 | 读本仓库源码得到 |
| 【MyGo】 | 读固定版本的 MyGo 文档或源码得到 |
| 【实测】 | 本次在 macOS 主机上交叉编译得到 |
| 【通识】 | 来自对平台接口的一般了解，本次没有联网核对，也没有上机验证 |
| 【估计】 | 工作量或比例的判断 |

## 1. 结论

1. **能编译，还不能启动。** 24 个包在 `windows` 与 `linux` 的 `amd64`、`arm64` 四个目标上全部编译通过，主程序也能链接出可执行文件【实测】。但是三个原生模块只有 Swift 实现，在其他平台上构造函数返回 `errors.ErrUnsupported`【MyGo】，而 [main.go](../main.go) 遇到桥接、捕获、识别任一构造失败都会直接退出【仓库】。因此现在的 Windows 与 Linux 产物启动即报错。
2. **建议先做 Windows 11。** 需要的系统能力都有公开接口，MyGo 已覆盖窗口、材质、托盘、快捷键、剪贴板监听、内容保护和截屏，主要空缺是模拟输入、来源应用识别和 OCR。
3. **Linux X11 可以做到接近完整的功能，但没有毛玻璃，也没有防截屏。** 适合作为 Linux 的第一个目标。
4. **Linux Wayland 只能提供受限版本。** 后台剪贴板监听、模拟粘贴、来源应用、窗口定位和静默截屏分别受协议或桌面环境限制，GNOME 受限最多。隐私忽略名单在 Wayland 上无法照搬，这一点应当作为发布的前置条件处理。
5. **代码复用度高。** 手写非测试代码中，约 94% 不需要重写；其中约 60% 属于平台无关层，约 35% 需要适配与复测，真正的平台实现只占约 3%【实测统计，归类为人工判断】。
6. **工作量**：Windows 11 约 63 至 100 人日，Linux 在此基础上再加约 45 至 75 人日【估计】。

## 2. 编译实测

### 2.1 命令与结果

产物放在仓库以外的临时目录，只编译，没有运行任何产物。环境为 `CGO_ENABLED=0`、`GOPROXY=off`，`go.mod` 与 `go.sum` 没有变化。

```sh
GOOS=<os> GOARCH=<arch> go build ./<每个包>
GOOS=<os> GOARCH=<arch> go build -o <临时目录>/ .
GOOS=<os> GOARCH=amd64 go vet ./...
GOOS=<os> GOARCH=amd64 go test -c ./<每个包>     # 只编译测试，不执行
```

| 项目 | windows/amd64 | windows/arm64 | linux/amd64 | linux/arm64 |
|---|---|---|---|---|
| 逐包 `go build`（24 个包） | 24 通过 | 24 通过 | 24 通过 | 24 通过 |
| 主程序链接 | 通过，PE，44.9 MB | 通过，PE，41.0 MB | 通过，ELF，44.1 MB | 通过，ELF，40.8 MB |
| `go vet ./...` | **失败 2 个包** | 未执行 | 通过 | 未执行 |
| `go test -c` | **失败 2 个包** | 未执行 | 全部通过 | 未执行 |
| MyGo `plugins/screencapture` | 通过 | 通过 | 通过 | 通过 |

体积为未剥离调试信息的开发构建，不能当作发布体积。24 个包是：根包、`internal/` 下 19 个、`modules/` 下 3 个、`locales`。

Windows 的两处失败都在测试代码，产品代码没有问题：

```text
vet: internal/migration/migration_test.go:539:18: undefined: syscall.Mkfifo
vet: ./app_batch4_final_test.go:88:22: undefined: syscall.Mkfifo
```

处理办法是把使用命名管道的用例移到带 `//go:build unix` 的测试文件。

**复测说明**：上表是 03:11 的结果。此后同一工作区并行接入多语言文案，重跑时出现与目标平台无关的半成品错误：03:15 为 `internal/ui` 与根包失败，其余 22 个包通过；03:17 只剩根包失败（`app_batch3.go:42`、`app_batch4.go:40` 引用 `locales` 有误），其余 23 个包通过。四个目标的报错完全相同。多语言改动收尾后应当重跑一次。

### 2.2 编译通过掩盖了什么

下列位置在其他平台能编译，行为却是缺失或不安全的：

| 位置 | 非 macOS 行为 | 影响 |
|---|---|---|
| `modules/*/*_native.go` | 构造函数返回 `errors.ErrUnsupported` | 应用无法启动 |
| `internal/migration/platform_other.go` · `statVolume` | 返回 `errors.ErrUnsupported` | 更改资料库位置必然失败，属于有意的安全拒绝 |
| 同文件 · `tryLock` | 恒为 `true` | 失去跨进程互斥。若只补 `statVolume` 而漏掉它，会留下并发迁移的风险 |
| 同文件 · `renameNoReplace` | 先检查再重命名 | 存在竞态，可能覆盖已有文件 |
| `internal/syncengine/machine_other.go` | 返回错误 | 不做机器绑定，资料库被复制到另一台电脑后只能靠写入流分叉识别 |
| `internal/ocr/onnx_runtime_stub.go` | 返回错误 | 增强 OCR 不可用 |
| `syncPath`（`internal/storage/residue.go`）、`syncFile` 与 `syncDir`（`internal/migration/staging.go`）、`syncFile` 与 `writeFileDurably`（`internal/vault/media.go`） | Windows 上以只读方式打开后调用 `Sync` | 见下文 |

**目录同步是 Windows 的隐藏阻塞点。** Windows 的 `FlushFileBuffers` 要求句柄带写权限，只读打开的文件或目录会得到拒绝访问【通识，没有上机验证】。仓库里这样做的有三组函数，按调用位置列出后果【仓库，源码核对】：

| 位置 | 同步对象 | Windows 上的后果 |
|---|---|---|
| `internal/vault/media.go` · `writeFileDurably` | 目录 | 重命名之后同步失败，随即**删除刚写好的目标文件并返回错误**。图片移入私密分组时写密文、移出时写回原图都走这里，两个方向都会失败 |
| `internal/vault/media.go` · `syncFile` | 文件 | 移出还原时若磁盘上已有同一份原图，同样返回错误 |
| `internal/storage/bootstrap.go` · `writeFileDurably` | 目录 | 写目录指针返回错误，尽管重命名已经成功 |
| `internal/storage/media.go` · 旧媒体路径改写（同用上面的函数） | 目录 | 视为复制失败而跳过，条目继续指向旧资料库里的文件 |
| `internal/storage/clip_repo.go` · `dropReplacedMedia` | 文件与目录 | 提前返回，被替换的旧图片一直保留 |
| `internal/storage/residue.go` · 删除媒体后的落盘 | 目录 | 文件已删除，但彻底删除与残留清理会报告失败 |
| `internal/storage/residue.go` · `rewriteBackup` | 文件与目录 | 旧备份的明文清理在替换之前就中止，备份保持原样 |
| `internal/migration/database.go` · 数据库快照 | 文件 | 迁移在复制数据库后中止 |
| `internal/migration/copy.go` 与 `staging.go` · `syncDir`、`syncTarget` | 目录与文件 | `syncDir` 只放过 `EINVAL` 与 `ENOTSUP`，遇到拒绝访问会中止迁移 |

私密分组的两处最严重：它不在迁移或存储的测试范围内，若只按存储与迁移排查，会留到真机使用时才暴露。建议把三组函数合并为一个按平台实现的同步函数，Windows 上以可写方式打开文件，目录同步失败按平台约定处理，并补上私密分组往返的真机用例。

这类问题编译期看不出来，必须在 Windows 真机跑存储、迁移与私密分组的全部测试。

另外，`errors.Is(err, syscall.ENOSPC)`、`EROFS`、`ENOTDIR` 这类判断在 Windows 能编译，但系统实际返回的是 Win32 错误码，空间不足与只读提示可能落入通用错误【通识】。

单实例锁已经接入：`main` 在打开资料库之前调用 `mygo.App.RequestSingleInstanceLock`，后启动的进程把主面板交给已在运行的实例呼出后退出【仓库】。macOS 通常由系统避免重复启动，Windows 与 Linux 会真的开出第二个进程，因此两个平台都依赖这把锁。锁按应用标识区分，`mygo dev` 的开发版与安装版不会互斥，却会打开同一份资料库，调试时不要同时运行。

## 3. 系统能力由谁提供

| 来源 | 当前承担的能力 |
|---|---|
| `modules/macbridge`（Swift 手写 620 行） | 剪贴板快照与变更计数、写入文本 · 图像 · 文件、前台与运行中应用、应用启停通知、模拟粘贴 · 按键 · 滚轮、权限检测与设置跳转、访达定位、打开链接 |
| `modules/maccapture`（Swift 手写 1,470 行） | 显示器与光标、冻结帧、选区连续抓帧、单窗口透明捕获、窗口枚举、遮罩层级提升、贴图跨空间、文字光栅化 |
| `modules/macvision`（Swift 手写 653 行） | Vision 文字识别、二维码与条码 |
| MyGo 核心 | 窗口与材质、全局快捷键、托盘、输入区域、内容保护、显示器信息、系统凭证存储、登录启动 |
| purego 与 `x/sys/unix` | 迁移的卷信息 · 锁 · 重命名、硬件标识、ONNX 动态库加载 |

MyGo 原生模块的语言支持【MyGo】：Swift 用于 macOS 与 iOS，Kotlin 用于 Android，**Rust 与 Zig 可用于 macOS、Linux、Windows**。同一模块可以并存多种语言，macOS 优先选 Swift，其余桌面平台依次选 Rust、Zig。官方把原生模块标为 Experimental，任何版本都可能有破坏性改动。

**实现语言建议**：

- Windows 与 Linux 的桥接、截屏优先用纯 Go。MyGo 自己的两个后端和截屏插件都是纯 Go，可以从 macOS 主机直接交叉编译，不引入新工具链。
- OCR、条码等依赖现成原生库的部分再考虑 Rust。本机没有检测到 `cargo` 与 `zig`，引入前需要征得同意，并准备各架构的构建环境。

## 4. 逐能力对照

难度依次为 Windows 11 / X11 / Wayland。「不可行」指没有通用公开接口。

### 4.1 窗口与外壳

| 能力 | macOS 现状 | Windows 11 | Linux X11 | Linux Wayland | MyGo 覆盖情况 | 难度 | 主要风险 |
|---|---|---|---|---|---|---|---|
| 窗口材质 | `VibrancyPopover` / `VibrancyHUD` | DWM Acrylic | 无 | 无 | Windows 11 22H2 起支持，两种材质都映射到 Acrylic；Linux 的 `SetVibrancy` 是空实现 | 低 / 中 / 中 | 见第 7 节 |
| 主面板 | 非激活 `NSPanel`，原应用保持激活 | 置顶工具窗，会成为前台窗口 | 置顶的 utility 窗口 | 有 layer shell 时为 overlay 层；GNOME 为普通窗口 | 已覆盖，语义不同 | 中 / 中 / 高 | 粘贴前必须等焦点真正回到目标窗口，现有固定延时需要重测 |
| 窗口定位 | 任意坐标 | 支持，每屏缩放不同 | 支持 | 普通窗口的位置由合成器决定，layer surface 可以定位 | 已覆盖，受协议限制 | 低 / 低 / 高 | 贴边停靠、跟随光标屏幕在 GNOME 上失效 |
| 截图遮罩 | 提升到 `screenSaver` 层级 | 置顶无边框窗，`PromoteOverlayWindow` 可用 `SetWindowPos` 实现 | 置顶窗口或 override-redirect | overlay 层；GNOME 需改用全屏窗口 | 部分覆盖 | 中 / 中 / 高 | 仓库当前明确设 `FullScreen: false`，GNOME 需要单独分支 |
| 桌面贴图 | 置顶，跨所有空间 | 可置顶；无法显示在所有虚拟桌面 | 置顶加 sticky | 有 layer shell 时可行；GNOME 上可能被遮挡 | `SetVisibleOnAllWorkspaces` 在 Windows 为空实现，在 Linux 只对 X11 生效 | 低 / 低 / 高 | 「跟随所有桌面」开关需按平台隐藏 |
| 局部穿透 `SetInputRegion` | 已用 | 支持，系统时钟节拍（15.6 ms）轮询切换 | SHAPE 扩展 | input region | 三个平台均已覆盖 | 低 / 低 / 低 | Windows 快速移动时切换有延迟 |
| 防截屏 `ContentProtection` | 已用 | `SetWindowDisplayAffinity` | 无 | 无 | Windows 已覆盖；**Linux 为空实现，不报错** | 低 / 不可行 / 不可行 | 设置项必须隐藏，不能让用户误以为受到保护 |
| 托盘 | 菜单栏图标 | 系统托盘 | StatusNotifierItem | StatusNotifierItem | 已覆盖 | 低 / 低 / 中 | GNOME 需要 AppIndicator 扩展才显示；没有托盘时要保留其他入口 |
| 全局快捷键 | Carbon | `RegisterHotKey` | X11 抓取 | GlobalShortcuts 门户 | 已覆盖，仓库已经传入 `ID` 与 `Description` | 中 / 中 / 高 | 见 4.4 |
| 登录启动 | 已接 | 用户 Run 项 | XDG autostart | XDG autostart | 已覆盖 | 低 / 低 / 低 | 无 |

### 4.2 剪贴板与粘贴

| 能力 | macOS 现状 | Windows 11 | Linux X11 | Linux Wayland | MyGo 覆盖情况 | 难度 | 主要风险 |
|---|---|---|---|---|---|---|---|
| 变更监听 | 每 300 ms 读取 `changeCount` | `AddClipboardFormatListener` | GTK `changed` 信号 | 同一信号，后台收不到变化 | `Clipboard.OnChanged` 已覆盖 | 低 / 低 / 高 | 见 5.2 |
| 变更计数 | 系统提供 | `GetClipboardSequenceNumber` | 无，需自行累加 | 无，需自行累加 | 未公开计数 | 低 / 中 / 中 | 仓库靠计数跳过自身写入，自行累加要处理异步次序 |
| 读写文本 · HTML · 图像 · 文件 | 已有 | 支持 | 支持 | 支持 | 已覆盖；外部单项上限 64 MiB | 低 / 低 / 中 | 大图转换耗时，需放到后台 |
| 来源应用 | `frontmostApplication` | `GetClipboardOwner` 与 `GetForegroundWindow`，再取进程路径 | `_NET_ACTIVE_WINDOW`、`WM_CLASS` | 没有通用接口 | 未覆盖 | 中 / 中 / 不可行 | UWP 宿主进程需要再解析一层；隐私名单依赖它 |
| 应用启停通知 | `NSWorkspace` 通知 | 窗口事件钩子或低频进程快照 | 低频扫描 `/proc` | 低频扫描 `/proc` | 未覆盖 | 中 / 中 / 中 | 失去零轮询特性；沙箱内看不到其他进程 |
| 模拟粘贴与按键 | `CGEvent` | `SendInput` | XTest | RemoteDesktop 门户或合成器专有协议 | 未覆盖 | 中 / 中 / 高 | 见 5.3 |
| 模拟滚轮 | 像素级 | 以 120 为一格 | 按键 4 / 5 | 门户滚轴事件 | 未覆盖 | 中 / 中 / 高 | 长截图的重叠量要重新标定 |
| 权限引导 | 辅助功能与录屏 | 无对应权限 | 无对应权限 | 门户对话框 | 未覆盖 | 低 / 低 / 中 | 引导页文案与流程要按平台区分 |

### 4.3 截屏、识别与数据

| 能力 | macOS 现状 | Windows 11 | Linux X11 | Linux Wayland | MyGo 覆盖情况 | 难度 | 主要风险 |
|---|---|---|---|---|---|---|---|
| 整屏冻结帧 | ScreenCaptureKit | Windows.Graphics.Capture | `XGetImage` / MIT-SHM | 截屏门户 | 截屏插件已覆盖；**插件在 X11 上也走门户** | 低 / 中 / 高 | 插件文档说明 Windows 会给被捕获内容画边框；150 ms 指标没有数据 |
| 排除自身窗口 | 捕获过滤器 | 给自身窗口设置 `ContentProtection` | 无，先隐藏再截 | 无，先隐藏再截 | Windows 部分覆盖 | 中 / 中 / 高 | 隐藏后要等合成器刷新，会增加延迟 |
| 选区连续抓帧 | 局部 `sourceRect` | 整屏录制后裁切 | 局部读取 | ScreenCast 门户加 PipeWire | 插件 `Record` 可用，没有局部参数 | 中 / 低 / 高 | 控制条在 Linux 上必须避开选区 |
| 窗口枚举与吸附 | `CGWindowList` | 插件 `Windows` | EWMH 窗口列表 | 插件返回 `ErrUnsupported` | Windows 已覆盖 | 低 / 中 / 不可行 | 层叠次序与不可见边框需修正 |
| 透明窗口捕获 | 保留圆角与系统阴影 | 单窗口捕获，阴影需自行合成 | 依赖合成器 | 用户在门户中选择 | Windows 部分覆盖 | 中 / 高 / 高 | 已有 `ErrWindowCaptureFallback` 回退路径可用 |
| 显示器与光标 | 已有 | `mygo.Screen` | `mygo.Screen` | 显示器可用，**窗口外光标恒为零点** | 已覆盖，受协议限制 | 低 / 低 / 中 | 光标所在屏幕无法得知 |
| 标注文字光栅化 | CoreText | DirectWrite，或纯 Go 字体栅格化 | 纯 Go 或 Pango | 同 X11 | 未提供导出接口 | 中 / 中 / 中 | 中文字体回退与行高会造成像素差异 |
| 文字识别 | Vision | 见第 6 节 | 见第 6 节 | 见第 6 节 | 未覆盖 | 高 / 高 / 高 | 体积、语言包、准确率 |
| 二维码与条码 | Vision | 没有合适的系统接口，需引入解码库 | 同左 | 同左 | 未覆盖 | 中 / 中 / 中 | 新依赖需先批准 |
| 系统凭证存储 | 钥匙串 | Credential Manager | Secret Service | Secret Service | 已覆盖，仓库已经用 `mygo.Secrets` | 低 / 中 / 中 | 单条上限 2,560 字节；Linux 可能没有服务 |
| 硬件标识 | `gethostuuid` | 注册表 `MachineGuid` | `/etc/machine-id` | 同 X11 | 未覆盖 | 低 / 低 / 低 | 克隆的虚拟机镜像可能重复 |
| 资料库迁移 | `Statfs`、`RENAME_EXCL`、`Flock` | 卷信息、不覆盖的 `MoveFileEx`、`LockFileEx` | `statfs`、`renameat2`、`flock` | 同 X11 | 未覆盖 | 高 / 中 / 中 | Windows 不能替换正在打开的文件；网络盘判断方式不同 |
| 局域网与 WebDAV 同步 | Go 标准网络库 | 可直接编译 | 可直接编译 | 可直接编译 | 不涉及 | 低 / 低 / 低 | Windows 防火墙首次询问；跨平台文件路径没有意义 |

系统凭证存储在仓库中只用于同步口令与相关密钥，已经有 `ErrSecretStore` 表示「凭证只在本次运行中有效」【仓库】。Linux 缺少 libsecret、会话总线或 Secret Service 时，MyGo 返回 `errors.ErrUnsupported`，可以沿用这条路径。还有一处安全差异：macOS 在其他应用读取凭证前会询问用户，Windows 与 Linux 允许同一用户的其他程序直接读取【MyGo】，安全说明需要如实写明。

### 4.4 快捷键不能直接沿用

仓库的全局快捷键写作 `Cmd+Shift+V` 一类【仓库】。MyGo 在 Windows 与 Linux 上把 `Cmd` 解释为 **Windows 键或 Super 键**【MyGo】，该键的组合大多由系统或桌面环境保留【通识】。需要做三件事：

- 默认值按平台给出。`CmdOrCtrl` 不能机械替换，否则 `⌘⇧V` 会变成 `Ctrl+Shift+V`，抢走很多应用的「纯文本粘贴」和 Linux 终端的粘贴。建议试用 `Ctrl+Alt` 系列，再按键盘布局排除与 `AltGr` 冲突的组合。
- `internal/window/shortcuts.go` 的归一化把 `Cmd`、`Super`、`CmdOrCtrl` 视为同一个键，这个假设只在 macOS 成立，冲突检测要按平台区分。
- 窗口内的 `ui.Super`（`internal/pin/view.go`、`internal/pin/ocr_overlay.go`）改为 `ui.Cmd`，后者在 macOS 为 Command，在其他平台为 Control【MyGo】。界面上的 `⌘ ⌥ ⇧` 也要按平台显示。

## 5. Wayland 的硬限制

Wayland 有意不让普通应用观察和控制其他应用。下面的限制来自协议，增加工时也无法完全消除。

### 5.1 全局快捷键

- MyGo 通过 GlobalShortcuts 门户注册，KDE Plasma 6 与 GNOME 48 以上提供；应用必须以桌面条目形式安装，免安装运行不可靠【MyGo】。
- 系统可能要求用户确认，用户可以拒绝或改成别的键。应用的设置页不能假定自己请求的键就是最终的键，应当用 `OnKeys` 的返回值显示。仓库目前没有接 `OnKeys`【仓库】。
- 其他桌面是否支持取决于各自的门户后端，没有门户时只能由用户在桌面设置里绑定一条命令，这要求应用提供命令行入口。

### 5.2 剪贴板监听

- MyGo 在 Linux 只监听 GTK 的剪贴板信号，文档提醒 Wayland 下是否收得到取决于桌面；源码中没有 data-control 协议的实现【MyGo】。
- Wayland 核心协议只向有键盘焦点的客户端发送剪贴板内容【通识】。AmberClipper 常驻后台，因此按现有方式会**漏掉绝大多数复制**。
- 可行路线有两条：在支持 `ext-data-control-v1` 或 `wlr-data-control` 的合成器上自行实现协议（KDE、Sway、Hyprland 等通常支持【通识】）；在 GNOME 上以 `GDK_BACKEND=x11` 运行，依靠 XWayland 的剪贴板桥接。后者的可靠性和各 GNOME 版本的差异没有验证，应当先做原型再决定是否支持。

### 5.3 模拟粘贴

- 没有统一的静默接口。RemoteDesktop 门户需要用户授权，并带有「正在远程控制」的系统提示；wlroots 系列有虚拟键盘协议；`uinput` 需要额外的设备权限【通识】。
- 建议默认采用「选中即复制，用户自行按 `Ctrl+V`」。这正是仓库现有的降级状态，不需要新交互。直接粘贴作为可选开关，只在用户主动授权门户后启用。
- 顺序队列自动附加 Tab 或回车、长截图自动滚动都依赖同一能力，Wayland 下默认关闭。长截图保留手动滚动拼接。

### 5.4 窗口定位

- 普通窗口不能设置或读取屏幕坐标。主面板贴边、记忆位置、光标所在屏居中、贴图按选区原位出现都会失效。
- KDE、Sway、Hyprland、COSMIC 可以用 layer shell 定位和置顶，前提是系统装有对应的库。**MyGo 文档写的是 `libgtk-layer-shell.so.0`，源码实际加载 `libgtk4-layer-shell.so.0`**【MyGo】，打包依赖应以源码为准。
- GNOME 没有 layer shell。MyGo 文档说明以 XWayland 运行时 GNOME 会保持窗口置顶，但得到门户快捷键时窗口拿不到焦点。两种方式各有损失。

### 5.5 截屏门户

- 截屏插件的 `Capture` 走 Screenshot 门户，一次得到整个桌面；`Record` 走 ScreenCast 门户加 PipeWire。插件文档说明每次都会询问用户，也不能按编号指定显示器或窗口【MyGo】。
- 「按下快捷键，150 ms 内出现冻结遮罩」在这种流程下无法保证，窗口吸附也没有数据来源。
- 较好的折中是首次授权后保持一个 ScreenCast 会话，截图时取最新帧。门户的恢复令牌可以减少重复询问【通识】，但插件源码里没有相关参数，需要扩展插件或自行实现。常驻会话会带来内存、耗电和系统录屏指示器三方面的代价，可能突破 80 MB 与 0.5% CPU 的红线。

### 5.6 来源应用与隐私名单

没有跨桌面的接口能得知前台应用。结果是密码管理器忽略名单、强制纯文本名单、来源应用筛选、按应用的智能规则全部失效。只剩剪贴板自带的隐私标记和内容检测两道防线。

建议：Wayland 下第一次启动时明确告知这一限制，默认开启敏感内容检测，并提供「暂停记录」的快捷入口。界面不得继续显示「已忽略密码管理器」之类的状态。

### 5.7 敏感内容标记

- `ClipboardOptions.Concealed` 的敏感标记在 Wayland 会话中读不到值，其他剪贴板管理器不会因此跳过内容，原因见第 8 节【MyGo】。自行实现 data-control 协议时，可以由应用直接提供 `x-kde-passwordManagerHint` 的值，能否被各管理器识别需要实测。

## 6. 离线 OCR 的替代

**现状先说明**：仓库的增强 OCR 目前只有框架。`PuregoONNXSession.Recognize` 在 macOS 上也始终返回「运行库不可用」，再回退到 Vision【仓库】。因此跨平台时**没有可以直接复用的识别引擎**，张量前后处理、模型来源和运行库打包都还要做。

| 方案 | 平台 | 优点 | 代价与不确定点 |
|---|---|---|---|
| Windows.Media.Ocr | Windows | 系统内置、离线、体积为零 | 依赖已安装的语言包；没有置信度，接口中的 `Confidence` 需要约定缺省值；中文小字准确率没有测过【通识】 |
| Windows 新版 AI 文字识别 | 部分 Windows 11 | 准确率可能更好 | 依赖特定硬件与应用包身份，不适合作为基线【通识】 |
| ONNX Runtime 加 PP-OCR | 三个平台，macOS 也受益 | 一套实现，结果一致 | 运行库与模型增加几十 MB【估计】；空闲卸载与内存上限要实测 |
| Tesseract | Linux 为主 | 发行版自带，许可清晰 | 中文截图与界面小字的效果通常不如 PP-OCR【通识】；依赖用户安装语言数据 |

**建议**：把 ONNX 做成三个平台共用的正式实现，Windows 另以系统 OCR 作为零下载的默认项，Linux 在模型未安装时显示明确的安装入口。下载模型需要用户主动触发，并沿用现有的 HTTPS 与 SHA-256 校验。

配套改动：设置与数据库中的引擎值目前为 `apple_vision` 与 `local_onnx`【仓库】。已有取值必须保持不变，新增平台引擎值，默认值改为按平台决定。条码识别与文字识别分开处理，需要单独选定解码库并确认许可。

## 7. 毛玻璃与视觉规范的降级

### 7.1 最坏底色下的对比度

现有主题靠系统模糊来压低背景反差。Linux 没有模糊，壁纸会原样透出。按「浅色主题叠在纯黑上、深色主题叠在纯白上」计算主面板底色的对比度【实测计算，只含 `PanelGlass` 一层，没有计入卡片底色】：

| 主题 | 当前透明度 | 正文对比度 | 次级文字对比度 | 次级文字达到 4.5:1 所需的不透明度 |
|---|---|---|---|---|
| 暖玉琥珀 | 0.60 | 5.90 | **2.68** | 0.78 |
| 烟熏琥珀 | 0.76 | 7.49 | **3.25** | 0.86 |
| 冰雾静蓝 | 0.68 | 7.94 | **3.38** | 0.79 |
| 松墨青灰 | 0.78 | 7.60 | **3.94** | 0.82 |

次级文字全部低于 4.5:1。Linux 若直接沿用现有透明度，会违反 [DESIGN.md](../DESIGN.md) 的硬性要求。

### 7.2 降级规则建议

| 条件 | 处理 |
|---|---|
| Windows 11 22H2 以上且透明效果开启 | 使用 Acrylic，保留现有层次。主题底色可以适度加重，接近系统 Acrylic 的观感 |
| Windows 关闭透明效果、节能、远程桌面、只有软件渲染 | 切换为接近不透明的实色层次。用 `c.Vibrancy()` 与 `Preferences().ReduceTransparency` 共同判断；前者能否反映节能与远程桌面没有验证 |
| Linux X11 与 Wayland | 面板与胶囊不透明度提升到 0.94 以上【估计值，需视觉评审】，用四档相近底色替代透明度阶梯。用户透明度滑杆的下限同步抬高，避免再次跌破对比度 |

其他视觉差异：

- **圆角**：规范要求主面板 20px。Windows 11 使用系统固定圆角（约 8px【通识】），带材质的窗口做不到 20px。建议接受系统圆角，并相应收紧内部圆角。Linux 可由原生 UI 自行裁切，需要合成器支持透明。
- **边框**：Windows 会给窗口画一条系统细边，MyGo 的普通窗口代码中没有看到关闭它的设置【MyGo】。它触碰「禁止 1px 硬边框」的红线，需要通过窗口句柄设置 `DWMWA_BORDER_COLOR`，并在真机确认。
- **阴影**：Linux 无边框透明窗没有系统阴影，由界面自绘时要留出透明边距，并用 `SetInputRegion` 让边距穿透。
- **字体**：当前字体栈为 `SF Pro Text, PingFang SC, Hiragino Sans GB, system-ui`。Windows 需要加入 Segoe UI Variable 与微软雅黑 UI，Linux 需要加入 Noto Sans CJK SC，等宽字体同理。字面宽度不同，卡片元信息与底栏要重新检查截断。
- **应用内模糊**：MyGo 的 glass 插件可以模糊窗口内部的内容，三个平台效果一致【MyGo】。它看不到窗口后方的桌面，适合速览与浮层，不能替代系统毛玻璃。

## 8. 隐私标记的对应

| 语义 | macOS | Windows | Linux |
|---|---|---|---|
| 敏感内容 | `org.nspasteboard.ConcealedType` | `ExcludeClipboardContentFromMonitorProcessing` | `x-kde-passwordManagerHint`，值为 `secret` |
| 临时内容 | `org.nspasteboard.TransientType` | 没有完全对应的标记，最接近的是 `CanIncludeInClipboardHistory` 值为 0【通识】 | 没有通用标记 |
| 自动生成 | `org.nspasteboard.AutoGeneratedType` | 没有对应 | 没有对应 |
| 禁止云同步 | 仅限本机写入 | `CanUploadToCloudClipboard` 值为 0【通识】 | 不适用 |
| 第三方约定 | 不适用 | `Clipboard Viewer Ignore`【通识】 | 不适用 |

- **写入**：MyGo 的 `ClipboardOptions.Concealed` 在 macOS、Windows 与 Linux X11 会写出第一行的标记【MyGo】，这三种环境可以把仓库的 `markTransient` 参数映射过去。**Wayland 不成立**：GDK 只提供 MIME 名称，标记的值由 X11 的 `xevent` 钩子应答，Wayland 下没有可读的值【MyGo】。Klipper、CopyQ 等会把从 AmberClipper 复制的敏感内容照常记入历史，只能靠定时清空剪贴板减轻，并应在界面上如实说明。
- **读取**：MyGo 没有「是否敏感」的读取接口。从源码看，Windows 的 `AvailableFormats` 会列出自定义格式名，没有过滤排除标记；Linux 会列出全部 MIME 名【MyGo，没有上机验证】。因此可以用纯 Go 判断。`CanIncludeInClipboardHistory` 等标记还要读取数值，不能只看名称是否存在。
- **读取顺序**：先查标记，命中后立即放弃，不再请求正文。macOS 的 Swift 实现在发现敏感标记后就短路返回，不把正文读入内存【仓库】，新平台要保持同样的次序。
- **规则落点**：`internal/privacy/guard.go` 已经按 `HasConcealed`、`HasTransient`、`HasAutoGenerated` 判断，新平台只要填对布尔值即可，不需要改规则。建议把 `ExcludeClipboardContentFromMonitorProcessing` 与历史标记都按「跳过」处理，宁可少记。
- **名单**：内置忽略名单是 Bundle ID，Windows 需要可执行文件名与应用包名，X11 需要 `WM_CLASS`。会议软件名单同理。名单按平台分开维护，用户已有的设置值保持不变。

KeePassXC、1Password、Bitwarden 等在 Windows 与 Linux 上各自写出哪些标记，本次没有验证，必须逐个实测。

## 9. 可复用比例

统计时间为 03:14，范围是仓库内的 Go 与 Swift 非测试文件。「有效行」去掉了空行与整行注释，百分比以手写代码 74,449 有效行为分母，7 个生成文件（10,956 有效行）不计入。

| 归类 | 包含 | 文件 | 物理行 | 有效行 | 占比 |
|---|---|---|---|---|---|
| A 平台无关层 | `domain` `storage` `syncengine` `migration` `vault` `settings` `smartrule` `textlab` `syntax` `theme` `ui` 等 | 111 | 56,692 | 44,439 | 59.7% |
| B 需适配与复测 | `capture` `clip` `ocr` `pin` `privacy` `window`，以及根包编排 | 53 | 34,585 | 25,857 | 34.7% |
| C macOS 平台实现 | 手写 Swift 与 `*_darwin.go` | 9 | 2,889 | 2,142 | 2.9% |
| D 模块契约与测试替身 | `modules/` 下手写 Go | 6 | 3,254 | 2,011 | 2.7% |

解读：

- A 与 B 合计 94.4%，都已经能在四个目标上编译。这个数字表示「不必重写」，**不等于 94.4% 已经可用**。
- 在 A 与 B 中搜索 `macbridge.`、`ui.Super`、`⌘`、`Bundle ID`、`辅助功能`、`访达` 等平台痕迹，命中 460 有效行，约占 0.65%。改动点集中，但这种文本匹配会漏掉行为上的差异，只能当作下限。
- A 层的 `storage` 与 `migration` 有第 2.2 节的 Windows 落盘问题，`ui` 有快捷键符号与 macOS 专有文案。
- 测试代码约 4.2 万物理行，多数通过注入替身运行，是移植时最有价值的安全网。
- 每个新平台预计新增 2,500 至 4,500 行实现【估计】，不含 OCR 引擎。

## 10. 分阶段路线与工作量

以下全部是**估计**，单位为人日，假设由一名熟悉 Go 与目标平台接口的开发者完成，并备有真机。不含等待审批、采购证书与设计评审的时间。

| 阶段 | 内容 | 人日 | 验收条件 |
|---|---|---|---|
| 0 · 打底 | 按平台选择桥接、捕获、识别实现；缺失能力改为逐项降级，应用不再退出；单实例锁（已接入，只需真机确认）；能力查询接口供界面隐藏入口；快捷键与字体按平台取值；修复测试编译；持续集成加入四目标编译 | 5 至 8 | 三个平台都能启动到主面板，macOS 行为与测试不变 |
| 1 · Windows 剪贴板闭环 | 监听、读写、隐私标记、来源应用、`SendInput` 粘贴、托盘、快捷键、存储与迁移的 Windows 实现、统一的落盘同步函数 | 21 至 32 | 主流密码管理器内容不入库；常用应用粘贴成功；存储、迁移与私密分组图片往返的测试在真机全部通过 |
| 2 · Windows 截图与识别 | 冻结帧、遮罩、窗口吸附、长截图、贴图、系统 OCR、条码、文字光栅化 | 25 至 40 | 多屏混合缩放坐标正确；遮罩弹出低于 150 ms |
| 3 · Windows 打磨与发布 | Acrylic 与实色降级、边框与圆角、安装包、代码签名、性能与内存 | 12 至 20 | 对比度与性能红线达标 |
| 4 · Linux X11 | 桥接、XTest、X11 截屏、无模糊主题、ONNX OCR、`deb` 与 `rpm` | 25 至 40 | Ubuntu 与 Fedora 的 X11 会话完成核心闭环 |
| 5 · Linux Wayland 受限版 | data-control、门户截屏与快捷键、layer shell、GNOME 的 XWayland 方案、限制说明 | 20 至 35 | KDE 与 GNOME 各有一份明确的能力清单，界面不展示做不到的功能 |

合计：阶段 0 至 3 为 63 至 100 人日，阶段 4 与 5 为 45 至 75 人日，总计 108 至 175 人日。

**建议先花 3 至 5 人日做四个原型**【估计】，结果会明显改变上面的区间：

1. Windows：从按下快捷键到冻结帧显示的耗时，以及截屏边框能否关闭。
2. Windows：面板隐藏后焦点归还的可靠性，含以管理员身份运行的目标窗口。系统会阻止普通进程向高权限窗口注入按键【通识】，需要能识别并降级为复制。
3. GNOME Wayland：XWayland 方式下后台剪贴板的漏记率。
4. ONNX：中文界面截图的识别质量、常驻内存与卸载后的回落。

**停止条件**：原型 3 若漏记明显，GNOME Wayland 应标为不支持，只支持 KDE 与 wlroots 系列。原型 1 若无法接近 150 ms，需要先与产品确认 Windows 的性能目标。

**平台基线建议**：Windows 11 22H2 以上。Linux 受 MyGo 要求的 GTK 4.14 约束，即 Ubuntu 24.04、Debian 13、Fedora 40 起【MyGo】。

MyGo 支持从任意系统交叉编译全部桌面目标【MyGo】。Windows 安装包在 macOS 上制作需要 NSIS，代码签名证书需要购买，这两项都要先征得同意。

## 11. 没有验证或不确定的事项

1. 没有在任何 Windows 或 Linux 环境运行产物，启动失败的结论来自源码路径。
2. `go vet` 与 `go test -c` 只在两个系统的 `amd64` 上执行，`arm64` 只做了编译；测试没有在目标平台执行过。
3. 多语言改动完成后的四目标编译需要重跑，见 2.1 节。
4. Windows 目录与只读文件 `Sync` 失败，来自对系统接口的了解，没有上机复现；2.2 节列出的后果由源码推出。
5. Windows Acrylic 在无边框透明面板、窗口失焦、远程桌面下的真实表现没有看过。MyGo 文档说明面板会保持激活外观，仍需真机确认。
6. Windows 截屏插件的首帧耗时、边框能否关闭、混合缩放下的坐标换算都没有测量。
7. `AvailableFormats` 能列出隐私标记，是读源码的结论，没有运行验证。
8. 各密码管理器在 Windows 与 Linux 写出的隐私标记没有逐一核对；Wayland 下缺少敏感标记的结论来自 MyGo 文档与源码，没有在合成器上验证。
9. GNOME、KDE、Sway、Hyprland 当前版本对 data-control、虚拟键盘、门户恢复令牌的支持情况没有联网核对。开工前应按当时版本重新列表。
10. XWayland 剪贴板桥接在 GNOME 后台场景的可靠性没有验证。
11. Windows.Media.Ocr 对未打包应用的可用性、中文效果与语言包安装体验没有验证。
12. ONNX 与模型的体积、许可、内存占用没有测量，仓库中也还没有可用的推理实现。
13. 跨平台同步时，文件类记录里的绝对路径、来源应用标识在另一系统上如何显示，没有逐条梳理。
14. MyGo 仍是 beta，原生模块标为 Experimental，升级可能改变本文引用的行为。
15. 第 7.1 节只计算了主面板一层底色，没有覆盖卡片、胶囊和四套主题的全部文字组合。

## 12. 主要依据

- 仓库：[main.go](../main.go)、`modules/*/mac*.go`、`modules/*/swift/`、`internal/migration/platform_*.go`、`internal/syncengine/machine_*.go`、`internal/syncengine/secrets.go`、`internal/window/`、`internal/privacy/guard.go`、`internal/ocr/onnx_session.go`、`internal/theme/theme.go`、[DESIGN.md](../DESIGN.md)。
- MyGo 文档：`docs/windows.md`（材质、面板、输入区域、内容保护）、`docs/native.md`（快捷键、凭证、显示器）、`docs/data-transfer.md`（剪贴板）、`docs/native-modules.md`、`docs/menus.md`（托盘、加速键）、`docs/distribution.md`、`docs/architecture.md`、`docs/ui/windows.md`、`docs/plugins/screencapture.md`、`docs/plugins/glass.md`。
- MyGo 源码：`internal/linux/window.go`（`SetContentProtection` 与 `SetVibrancy` 空实现）、`internal/linux/clipboard.go`、`internal/linux/layer.go`、`internal/linux/system.go`（光标位置）、`internal/linux/hotkey_portal.go`、`internal/windows/window.go`（材质映射、内容保护）、`internal/windows/taskbar.go`（虚拟桌面空实现）、`internal/windows/clipboard.go`、`plugins/screencapture/`。
