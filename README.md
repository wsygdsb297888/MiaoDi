# 🐾 喵递 MiaoDi（像素邮局版）

**话，让猫叼过去。**

把手机变成最懂你的猫信使——手机打字/语音输入，电脑光标实时上屏。
一个 **6.65 MB 的单文件 exe**，零依赖、免安装、空闲物理内存约 **20 MB**，双击即用。

---

## 界面预览

<table>
  <tr>
    <td align="center"><img src="docs/screenshots/phone-light.png" width="250" alt="手机端 · 浅色"><br><sub>手机端 · 浅色（待机叼信）</sub></td>
    <td align="center"><img src="docs/screenshots/phone-typing.png" width="250" alt="手机端 · 打字中"><br><sub>手机端 · 打字中（叼信奔跑）</sub></td>
  </tr>
</table>

<table>
  <tr>
    <td align="center"><img src="docs/screenshots/status-light.png" width="390" alt="电脑控制页 · 浅色"><br><sub>电脑控制页 · 浅色</sub></td>
  </tr>
</table>

---

## 最新修复（代码审查）

- **撤回链路补齐确认**：点撤回后等服务端回执再改手机输入框；不在当前电脑基线里的旧段不再误删文字或误多退格；撤回在途时迟到的同步回执不会把内容加回历史。
- **异常输入更稳**：`SendInput` 部分成功时继续补发剩余部分，不再重复已打前缀或丢尾字；空剪贴板诊断后真正还原为空；带专属标记的探针不再误触发「电脑介入」。
- **并发与状态对齐**：清空翻篇 / 电脑介入的广播在锁内完成；自动分段计时器在清空或电脑介入时取消；控制页断网后不再残留可复制的旧 IP。
- **调试变量兑现**：`CATDB_NO_TRAY=1` 真正不创建托盘窗口（无头测试用）；Service Worker 缓存版本升至 `miaodi-pixel-v9`。
- **托盘菜单修复**：消息循环锁定系统线程、菜单回调异步执行，修复右键菜单偶发不弹/点击无反应；左键直接打开控制页（系统默认浏览器改用 ShellExecuteW）；刷新二维码/验证码通过 SSE 立即推送到控制页，不再等 3 秒轮询；复制地址前先失效网卡缓存；开机自启校验注册表是否指向当前 exe；新增单实例保护，重复启动只打开已有控制页，不再出现双托盘图标和递增端口。

---

## 本次更新（v1.1.0）

- **像素邮局视觉重做**：手机端与电脑控制页全部改为硬边像素风 + 动效（不再使用 SVG 贴纸和 emoji 图标）。
  - 像素猫精灵采用开源素材（LuizMelo《Pet Cats Pack》Cat 1 橘猫，CC0 公共领域，https://luizmelo.itch.io/pet-cat-pack ）：裁剪成 43×25 帧、去掉半透明毛边并加 1px 深色描边，配 6×5 像素小信封——待机/控制页叼信慢走、打字叼信奔跑、断线趴睡信封放在身旁、电脑介入让路、送达喵喵开心。每帧按屏幕物理像素整数倍预渲染成实心色块后 1:1 绘制，避免浏览器拉伸产生模糊马赛克；素材与许可说明在 `internal/webfs/web/sprites/`，已预缓存到 Service Worker。
  - 送信飞信动效：收到电脑回执时像素信封沿抛物线飞向「电脑」徽章并炸开像素星星；动画结束 RAF 自动停止，平时零 CPU 占用。
  - 昼夜两套主题（深空星空邮局 / 奶油晴空信纸），支持跟随系统；URL 加 `#dark` 或 `#light` 可一键指定主题。
  - 电脑控制页新增 5×7 像素点阵口令牌、像素状态舞台，以及**多网卡 IP 点选切换二维码**（哪个网段手机能连就选哪个，二维码同步换）。
  - 可选 8-bit 合成音效（设置中开启，默认关闭，零音频文件）。
- **代码 Bug 修复**（均已加回归测试）：
  - **超长文本误清剪贴板图片**：旧版超过 200 字回退剪贴板粘贴时只备份文字，会冲掉你剪贴板里的截图；现改为全格式剪贴板备份/恢复，遇到无法安全备份的格式则完全不碰剪贴板、改走分段 Unicode 直输。
  - **大批量退格卡死积压**：旧版每删 1 字约 50ms（删 100 字要 5 秒），现改为批量 `SendInput` 一次提交，降至毫秒级。
  - **自我注入按键误判为「电脑介入」**：注入完成后保留 20ms 缓冲再清除标志，避免全局钩子延迟回调误触发翻篇。
  - **托盘刷新口令踢不掉已连接手机**：现在刷新口令会主动断开全部现有 WebSocket，旧手机必须重新输入新口令才能继续打字。
  - **刷新二维码名不副实**：现在「换一张新二维码」会真正吊销未使用的旧二维码 Token（已连接设备不受影响）。
  - **热键大写配置失效**：`CATDB_HOTKEY=A` 现在也能正常识别。
  - **图标 MIME 类型错误**：SVG 统一返回 `image/svg+xml`，全站响应补齐 `X-Content-Type-Options: nosniff`。
  - **重连基线错位**：手机端重连后先等服务端下发 `baseline` 对齐再补发断线新增文字，避免误删或整段重打电脑已有内容。
  - **F9/托盘清空时旧内容被重新上屏**：服务端发来的 `clear_with_blur` 现在只清空手机端并复位界面，不再把防抖期内未发送的全文当作 diff 回发（此前会在基线已复位后把旧内容整段重打一遍）。
  - **中文输入法选词回车误清空**：`keydown` 在 `isComposing` / 组合输入期间直接忽略回车，不再把确认候选误判为发送清空。
  - **认证网络错误提示**：断网/请求失败时提示「网络错误」并恢复按钮，不再误报为口令错误。
  - **托盘复制地址不刷新**：改为每次点击时动态读取当前网卡地址，启动时没联网或中途切换 Wi-Fi 后也能复制到最新地址。
- **轻量化与性能**：
  - 编译参数增加 `nethttpomithttp2`（本工具只走 HTTP/1.1 + WebSocket，去掉无用的 HTTP/2 栈）与 `-buildid=`，主程序由 7.72 MB 降到 **7.24 MB**；诊断工具 `verify.exe` 由 2.59 MB 降到 **1.72 MB**。
  - 继续减重：`GOEXPERIMENT=nojsonv2` 避开 Go 1.27 默认启用的 JSON v2 实现（约省 490 KB）；二维码输出由 PNG 改为 SVG，并用内嵌裁剪版 `internal/qrmini` 替代 `go-qrcode`（去掉 image/png 与压缩库链路），主程序再降到 **6.65 MB**，空壳 Hello World 为 1.65 MB，详见下方「为什么是 6.6 MB」。
  - 图标改为纯 Go 代码绘制的像素画（不再依赖 `oksvg`/`rasterx` 矢量库，已清理依赖）；图标资源缩小约 80%，PWA 小图标仅几百字节。
  - 内存软上限 `debug.SetMemoryLimit(32MB)`；WebSocket 心跳改为全局单 goroutine（旧版每个连接一个 ticker goroutine）；控制页轮询复用二维码 dataURL 缓存，不再每 3 秒重算 PNG；收紧 WS 与请求体缓冲上限，无变化 diff 直接跳过不入队。
- **字体修复**：
  - 旧版把 `Courier New` 排在字体栈首位，遇到中文时 Windows 会按字体链接直接回退到宋体，后面的微软雅黑不生效；且 800/900 粗体在中文下呈现发糊的伪粗体。
  - 现拆分为 `--font-ui`（系统中文无衬线优先：苹方 / HarmonyOS Sans / MiSans / 微软雅黑）与 `--font-mono`（等宽仅用于口令、IP、输入框等字符区），全局字重收敛到 700，中文界面恢复清晰。
- **性能优化（均有基准/测试）**：
  - `ComputeDiff` 改按字节比较公共前缀并回退到 UTF-8 码点边界，输入热路径零分配：3500 字长文单次 diff 约 30µs / 28KB 分配 → 约 2µs / 0 分配；模拟连打 2000 字累计分配约 17MB → 0，并新增 5000 组随机差分测试保证与旧版语义一致。
  - 网卡地址枚举在 Windows 上一次耗时约 45-75ms、分配 85KB，而控制页每 3s 轮询都会调用；现缓存 30s（无网络时 3s 自动重试），`/__status` 基准约 44.6ms / 96KB → 0.16ms / 8.3KB。
  - 控制页像素猫使用精灵图逐帧 `drawImage`（替代旧版逐像素几何绘制），标签页切到后台时暂停动画与 3s 轮询，切回立即刷新。
  - 差异计算进一步改为 256 字节块比较（`runtime.memequal` 内联向量化）+ 块尾逐字节 + UTF-8 码点边界回退：长段落追加基准 -89%（5235→562ns），删尾改字 -95%（11255→599ns），全程 0 分配；附 2 万组随机差分测试与变异体敏感性测试（`engine_diff_prop_test.go`），基准见 `bench_extra_test.go`。
  - Windows 按键注入减少固定等待并自识别：去掉每次注入后固定 20ms 硬睡，Ctrl+V 组合键合并为单次 `SendInput` 提交 4 个事件；所有自家注入带 `ExtraInfo` 专属标记，全局键盘钩子和电脑介入检测直接放行标记输入。端到端真实记事本落字 A/B（ABBA×4，bootstrap 95%CI）：纯追加中位延迟 23.05→2.44ms（改善 20.61ms，CI 20.34~20.83），删尾重打 56.45→20.55ms（改善 35.89ms），10 段连续突发排空 398.74→205.86ms（改善 192.88ms）；`TestLiveHookIgnoresTaggedInput` 默认跳过，设 `MIAODI_TEST_LIVE_HOOK=1` 可启用真实全局钩子验证。
  - 前端减负（手机页云朵改 `transform` 合成层动画避免逐帧触发布局、猫画布按可见签名去重重绘、历史列表内存缓存且面板收起时只更新角标；控制页 IP 标签与像素口令仅在数据变化时重建/重绘）：4 倍 CPU 降速模拟中端手机下，手机待机 4s `LayoutCount` 47→0、猫画布重绘 40→13 次、`TaskDuration` 约 1.08→0.22s；20 条历史连收新增 DOM 节点 2800→0、localStorage 读取 41→1 次、纯同步执行 33→10.3ms；控制页连续 10 次刷新 `wallMs` 中位 57.9→37.8ms、IP 标签节点移除 30→0、口令画布重画 10→0 次。Service Worker 缓存已升至 `miaodi-pixel-v9`。

---

## 快速开始

### 运行
双击 **`dist/MiaoDi.exe`**：
1. 浏览器自动打开控制页，显示手机访问地址、像素点阵口令、二维码
2. 手机连同一 Wi-Fi，扫码（或输地址 + 口令）即可连接；若电脑有多个网卡，二维码不好扫时点控制页上的其它 IP 小标签换码
3. 托盘图标常驻：左键直接打开控制页；右键菜单：打开控制页 / 复制地址 / 刷新口令 / 刷新二维码 / 开机自启 / 退出

> 首次运行 Windows 防火墙可能弹窗，勾选「允许访问专用网络」。

### 一键从源码构建（推荐）

双击 **`build.bat`**，或在 PowerShell 中运行：

```powershell
.\build.ps1            # 自动执行 go vet + 全量测试 + 生成像素图标 + 精简编译
.\build.ps1 -SkipTests # 跳过测试快速打包
```

脚本会自动寻找 `go`（PATH 找不到时自动尝试 `D:\Tools\Go\bin\go.exe` 和 `C:\Program Files\Go\bin\go.exe`）。
要求 Go 1.27+，`CGO_ENABLED=0`（无需 C 编译器）。所有操作都在当前项目目录内完成，不需要 `doumao-go/` 子目录。

手动编译核心命令（供参考）：

```powershell
$env:GOEXPERIMENT = "nojsonv2"
go run ./cmd/icon
go run github.com/akavel/rsrc@v0.10.2 -ico internal/tray/icon.ico -o rsrc.syso -arch amd64
go build -tags nethttpomithttp2 -trimpath -ldflags "-s -w -H windowsgui -buildid=" -o dist\MiaoDi.exe .
go build -trimpath -ldflags "-s -w -buildid=" -o dist\verify.exe ./cmd/verify
```

> **为什么不用 UPX 加壳压到 3 MB？** 本程序带全局键盘钩子与模拟按键，UPX 加壳是杀软高敏特征，极易触发 Defender 误报拦截，因此坚持不加壳。

**为什么是 6.65 MB（还能不能再小）？** 逐层拆开：

| 组成 | 约占用 | 能否省 |
|---|---|---|
| Go 运行时 + 类型元信息 + 内嵌资源底座 | ~4.3 MB | 不可省；空壳控制台 Hello World 就要 1.65 MB |
| `net/http` 连带 `crypto/tls`、`crypto/x509`、FIPS 算法表 | ~1.1 MB | 要砍需完全自写 HTTP 服务端，改造大、易出安全坑 |
| `encoding/json`（已切回 v1 实现） | ~0.2 MB | 已用 `GOEXPERIMENT=nojsonv2` 省掉 v2 的 ~490 KB |
| 系统托盘 systray + DBus | ~50 KB | 已是最小 |
| 前端 HTML/SVG 图标/像素猫精灵（内嵌） | ~0.1 MB | 猫咪精灵图合计约 5 KB |

已做过的减重：`nethttpomithttp2`、`-s -w`、`-buildid=`、纯 Go 像素图标、`GOEXPERIMENT=nojsonv2`、SVG 二维码 + 裁剪版 `internal/qrmini`（MIT，© Tom Harwood，仅保留编码与点阵输出，位于 `LICENSE` 同目录保留原许可说明）。继续压缩只剩「自写 HTTP/WebSocket 栈」或 UPX 加壳两条路，都不划算。

---

## 功能

| 功能 | 说明 |
|---|---|
| **实时同步** | WebSocket 局域网传输，手机敲字电脑几乎同时上屏 |
| **Smart Rebase** | 电脑端有真实输入时自动「翻篇」，手机下次输入作为新内容追加，不倒改你刚编辑的文字 |
| **像素动效小剧场** | 小猫随打字/连接/介入/断线实时换动作，送信有抛物线信封与像素粒子特效（后台自动停帧省电） |
| **多重认证** | 口令（错误锁定+指数退避）、二维码一次性 Token、可复用会话凭证、可信 IP 兜底 |
| **多网卡切换** | 控制页一键切换二维码指向的网卡 IP，解决虚拟网卡/双网卡扫码不通 |
| **发送历史** | 重发、撤回（末尾块精准退格，中间块只提示不盲删） |
| **快捷短语** | 一键发送常用语句，走独立注入通道不污染正文基线 |
| **自动分段** | 语音停顿指定秒数自动换行 |
| **F9 热键** | 电脑端一键清空手机输入框并收起键盘（支持配置大小写字母与 F1–F12） |
| **PWA** | 可添加到手机主屏，全屏运行像原生 App |
| **开机自启** | 托盘菜单开关，写注册表 Run 键 |

---

## 配置

复制 `.env.example` 为 `.env` 放在 exe 同级目录，或直接设环境变量：

| 变量 | 默认 | 说明 |
|---|---|---|
| `CATDB_PORT` | 5000 | 服务端口（被占用自动递增） |
| `CATDB_HOTKEY` | f9 | 清空热键（支持 a-z / A-Z / f1-f12） |
| `CATDB_AUTH_ENABLED` | true | 是否启用连接认证 |
| `CATDB_AUTH_CODE` | 空 | 固定口令，留空则每次启动随机生成 |
| `CATDB_CODE_LENGTH` | 4 | 随机口令位数（4–12） |
| `CATDB_MAX_ATTEMPTS` | 3 | 错误次数上限 |
| `CATDB_LOCK_SECONDS` | 30 | 锁定时长（指数退避，上限 10 分钟） |
| `CATDB_TOKEN_TTL` | 300 | 二维码 Token 有效期（秒） |
| `CATDB_WS_TOKEN_TTL` | 120 | WebSocket 连接 Token 有效期（秒） |
| `CATDB_WS_IDLE_SECONDS` | 120 | 空闲超时断开（0 = 禁用） |
| `CATDB_SESSION_TTL` | 86400 | 会话凭证有效期（秒，滑动续期） |

调试专用变量：`CATDB_NO_BROWSER=1`（启动不自动开浏览器）、`CATDB_NO_TRAY=1`（不挂托盘图标，用于无头测试）。

---

## 目录结构（已拍平整理）

```
MiaoDi/                          # 项目根目录（直接在 D:\Download\MiaoDi 下开发，不再有嵌套 doumao-go）
├── main.go                      # 入口：配置→端口绑定→服务→钩子→托盘
├── signals.go                   # 退出信号处理
├── build.ps1 / build.bat        # 一键检查、测试、打包脚本
├── docs/screenshots/            # README 展示用界面截图
├── rsrc.syso                    # PE 图标资源段（构建生成，不入库）
├── dist/                        # 构建产物目录（.gitignore 忽略，不入库）
│   ├── MiaoDi.exe               # 主程序（6.65 MB）
│   └── verify.exe               # 输入链路诊断工具（1.72 MB，命令行运行）
├── cmd/
│   ├── icon/main.go             # 纯标准库像素小猫图标生成器（无第三方绘图依赖）
│   └── verify/                  # 真机输入链路诊断工具源码
└── internal/
    ├── config/config.go         # .env + CATDB_* 环境变量
    ├── auth/auth.go             # 口令/二维码Token/会话/可信IP + 吊销
    ├── rebase/engine.go         # Smart Rebase 状态机 + rune 级 diff（核心）
    ├── netutil/ip.go            # 局域网 IP 探测与网卡优先级排序
    ├── qrmini/                  # 裁剪版 go-qrcode（MIT，仅编码+点阵，输出 SVG 二维码）
    ├── webfs/                   # go:embed 前端（单文件分发）
    │   └── web/                 # index.html / status.html / manifest / sw.js / icons / sprites
    ├── server/                  # HTTP 路由 + WebSocket + 心跳 + 控制页
    ├── input/                   # SendInput 批量退格/Unicode + LL 键鼠钩子（纯 syscall）
    └── tray/                    # 托盘 + 开机自启（注册表）
```

---

## 技术要点与安全性

- **WS 协议**：`ping/pong`、`config`、`diff`（含 `synced` 回传）、`inject`、`undo`、`rebase`、`reset`、连接下发 `session`+`baseline`、未认证回 `auth_required`
- **中文安全**：所有 diff / 退格 / 撤回按 rune（码点）计算，不会切坏多字节字符
- **并发安全**：WS 写锁下沉到连接对象；所有模拟输入经单一 worker 串行执行；心跳全局单例并在关闭时安全回收
- **安全防护**：恒定时间比较、CSWSH Origin 校验、Host 头白名单防 DNS rebinding、控制页与 `/__status` 仅限本机回环访问（局域网设备访问返回 403）、二维码 `ip` 参数白名单校验
- **输入模拟**：优先 Win32 `SendInput` Unicode 直输（不触碰剪贴板）；超长文本回退剪贴板粘贴时全格式备份恢复原有剪贴板；LL 键鼠钩子回调恒传链，绝不吞系统按键

---

## 故障排查

手机连不上或打字没反应：

1. 手机和电脑是否在**同一 Wi-Fi**（路由器开「AP 隔离」会连不上）
2. 电脑上先**点击目标窗口**（如微信输入框），确保焦点在那里
3. 电脑有多个 IP 时，在控制页切换 IP 标签再扫对应的二维码
4. 控制页显示 `clients` 是否 ≥ 1（0 = 手机未连上）
5. 在终端运行 `dist\verify.exe` 检查本机输入链路是否正常

---

## License

[MIT](LICENSE)
