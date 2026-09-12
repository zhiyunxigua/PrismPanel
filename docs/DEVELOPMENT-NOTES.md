# PrismPanel 开发笔记（WinApp 国际版启动器 / 构建 / 已知坑）

> 本文档汇总本项目已知的开发信息，便于测试与排查。最后更新：2026-09-13。

## 项目结构
- `panel/`：Go 管理端（MySQL，含 SQLite 回退 `modernc.org/sqlite` + `toSQLite` 翻译器）。
- `daemon/`：Go 守护进程（文件/控制台/部署/防火墙，WebSocket 控制台）。
- `winapp/`：Go + Wails v2 的 Windows 客户端（国际版 MC 启动器、面板桥接）。
- `frontend/`：Vue3 + Element Plus + lucide 图标，CSS 变量主题（`--app-surface` 等）。
- `prism-plugin/`：Java 插件。
- `EG/Plain Craft Launcher 2/`：PCL2 官方源码（只读参考，见 `docs/PCL2参考笔记.md`）。
- `build/`：build-all.bat 输出目录（windows-amd64/…/winapp/PrismPanel.exe）。

## 构建环境与命令
- Go：`C:\Program Files\Go\bin\go.exe`（1.27）；Node：`C:\Program Files\nodejs\npm.cmd`（node 不在 PATH 时需手动加）。
- **GOPROXY 必须设 `https://goproxy.cn,direct`**（proxy.golang.org 国内不可达）。
- 全量构建：`build-all.bat windows`（前端 npm build → panel/daemon/WinApp → 嵌入 dist）。
- 前端单独构建：`frontend` 目录下 `npm run build`。
- 验证：`go build ./...`、`go vet ./...`；`go test ./internal/game/` 偶发被安全软件拦截（见已知坑）。
- `.bat` 必须 CRLF + 纯 ASCII（cmd 对 LF/UTF-8 中文解析错乱）。

## WinApp 国际版启动器功能清单
- 版本：下载安装（多源镜像）、Fabric 安装（"装 Fabric"独立入口）、删除（带重试）、每版本独立 `.minecraft`（`minecraft/<版本>/.minecraft`，`PRISMPANEL_MC_DIR` 覆盖根目录）。
- 启动：离线（UUIDv3）/微软设备码/第三方（authlib-injector）；启动版本可每版本指定（UseFabric/LaunchVersion）；自动选 Java（系统扫描→自动下载运行时）。
- Mod 管理：启停（`.disabled` 后缀重命名）、删除、打开目录、Modrinth 搜索/安装。
- 设置（总设置页 `/settings`，WinApp 专属）：并发数(1-64 默认16)、镜像(auto/bmclapi/off/自定义)、游戏目录、默认 Java、默认内存、**开发者模式**。
- 开发者模式：`minecraft/dev-mode.log` 记录所有操作与反馈（前端 `callWinApp` 统一拦截 + 后端 devOp），总设置页可查看/清空/打开。
- 下载队列：`prism:mc-download` 事件实时推送，最多 3 个版本并行，可取消/移除/清空；资源文件每 50 个上报「资源文件 X/Y」。

## 下载系统（对齐 PCL2）
- `mcCandidateURLs` 候选源顺序：默认镜像优先、官方兜底；官方源测速 <4s 才官方优先（`mcSourcePrefersOfficial`）。
- 源健康记忆（`mcHostHealth*`）：网络失败主机跳过、慢速主机降级末尾（10 分钟）。
- 镜像映射：root/maven/libraries/assets/fabric-meta；BMCLAPI `https://bmclapi2.bangbang93.com/`。
- Modrinth 走 `mod.mcimirror.top` 兜底镜像。
- 超时：拨号 15s / 响应头 30s / 整体 60s；`.part` 完整文件直接复用改名。

## 启动参数（对齐 PCL2）
- 版本 JSON `arguments.jvm` 占位符必须全部替换（`${classpath}` 等），否则 Java 报"找不到主类"。
- Java 要求以版本 JSON `javaVersion.majorVersion/component` 为准（26.2 → 25 / java-runtime-epsilon）。
- 进程环境变量 `APPDATA/appdata` 指向游戏目录；`java.exe`（非 javaw）。

## 文件临时凭证与路径传输（2026-09「上传文件失败」事故）
- **票据五项绑定**：daemon 消费文件票据时比对 `scope / resource_type / resource_id / method / path`，任一项不一致即 `PERMISSION_DENIED`。文案已改为点名不一致字段并给出双方取值：`临时凭证不允许当前文件操作（path 不一致：票据 "Log5.txt"，请求 "."）`；同时 daemon 记一条 WARN `file ticket rejected`（含 scope/resource/method/path/query_path/header_path），客户端与运维两侧都能一次定位。
- **路径双通道**：所有发送方在文件请求里同时发送 `?path=` query 与 ASCII 安全的 `X-Prism-Path` header —— panel → daemon 走 `panel/internal/daemon/client.go` 的 `applyLegacyPathHeader`（覆盖代理转发与下载导出），WinApp「本机打开→自动回传」走 `winapp/internal/fileopen/service.go` 的分块上传。新版 daemon 以 query 为准，只识别该 header 的旧版 daemon 也能取到路径。**非 ASCII 路径不写 header**（Go 客户端写非 Latin-1 头值会直接报错 `invalid header field value`），中文路径必须配合新版 daemon。
- **症状对照**：只有「列目录」正常，上传/读取/编辑/删除全部报「临时凭证不允许当前文件操作」= daemon 读到的请求路径为空（被归一成 `.`）。列目录正常是因为它的路径本来就是 `.`，与票据一致。
- **版本必须同批部署**：`build-all.bat windows` 产出的 `build/windows-amd64/{daemon,panel,frontend,winapp}` 整树替换。旧 daemon + 新 panel：ASCII 路径靠 header 兜底可用，中文路径仍失败；换成新 daemon 后全部恢复。**替换 exe 时务必保留 `daemon/data/`（secret.json、实例配置）与 `panel/data/master.key` + `panel.yaml`，否则节点令牌失效/无法解密。**
- **回归测试**：`daemon/internal/api/file_ticket_mismatch_test.go`（query 路径成功、缺路径时报 path 不一致、header 兜底成功、scope 不一致点名）、`panel/internal/daemon/file_path_header_test.go`（ASCII 补发 header、非 ASCII 不写 header）、`winapp/internal/fileopen/service_test.go`（分块回传同样双通道）。

## 已知坑
- **不要用 PowerShell `Get-Content -Raw`/`Set-Content` 改 Go 源文件**（按 GBK 读 UTF-8 → 中文乱码吞换行，曾损坏 app.go 等）。编辑一律用 write/edit 工具（UTF-8 无 BOM）。
- `go test` 偶发被安全软件拦截（"An Application Control policy has blocked this file"）；可用 `go vet` 验证编译，或 `go test -c -o <其他目录>` 后直接运行测试二进制。
- 新构建的 exe 未签名（build-all 会覆盖旧签名）；如需签名以管理员运行 `C:\Users\13602\AppData\Local\Temp\opencode\resign.ps1`（证书 `CN=PrismPanel Dev`，指纹 `9B076FEFF20C03AC2CB48A3E4F1181AE1F3EC8C9`）。
- 游戏日志在 `%LOCALAPPDATA%\PrismPanel\game-cache\logs\mc-*.log`；开发者日志在 `minecraft\dev-mode.log`。
- 启动失败排查：先看 mc-*.log 的 JVM 报错（如 `Unrecognized option: --sun-misc-unsafe-memory-access=allow` = Java 版本过低）。
