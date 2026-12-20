# PrismPanel 部署说明

本文说明面板、守护进程和独立会话管理器 prism-sessiond 的部署与连接方式。

三个进程是独立软件，不要互相作为子进程启动：

```text
浏览器 / WinApp
    -> 面板 prism-panel
        -> 守护进程 prism-daemon（管理 WebSocket）
            -> 会话管理器 prism-sessiond（本机 socket + token）
                -> Minecraft / 代理服进程
```

- 面板负责登录、权限、审计、节点管理和请求转发。
- 守护进程负责节点上的服务器配置、文件、控制台和生命周期。
- prism-sessiond 负责真正拉起、持有和恢复游戏进程。守护进程重启时，正在运行的服务器继续留在 prism-sessiond 里。

## 1. 构建产物

在仓库根目录改 `build.bat` 顶部的 `APP_VERSION`，然后执行：

```bat
build.bat
```

每个目标平台会生成：

```text
build/<os>-<arch>/
  panel/prism-panel[.exe]
  daemon/prism-daemon[.exe]
  sessiond/prism-sessiond[.exe]
  sessiond/prism-session[.exe]
  frontend/
  winapp/PrismPanel.exe        （只有 windows-amd64 有）
build/plugin/                  Prism-Spigot/Bungee/Velocity.jar
build/PrismPanel-winapp-<version>.zip
```

prism-session 只是前台客户端，用来 SSH/本机手动查看和进入会话，不是守护进程的附属进程。

## 2. 部署面板

面板需要：

- Go 构建好的 prism-panel
- MySQL 8.0+
- 前端静态目录 frontend/dist

先创建数据库：

```sql
CREATE DATABASE prismpanel
  CHARACTER SET utf8mb4
  COLLATE utf8mb4_unicode_ci;
```

把 prism-panel 和前端目录放到同一台机器，例如：

```text
/www/PrismPanel/panel/prism-panel
/www/PrismPanel/frontend/dist
```

首次启动：

```bash
cd /www/PrismPanel/panel
./prism-panel --config /www/PrismPanel/panel/panel.yaml
```

首次运行会生成：

- panel.yaml
- data/master.key

master.key 用来加密节点长期令牌，丢失后已保存的节点令牌无法解密。

最小配置示例：

```yaml
server:
  listen: 127.0.0.1
  port: 8080

database:
  url: 127.0.0.1:3306
  username: root
  password: replace-with-your-password
  name: prismpanel
  table_prefix: prism_

frontend:
  directory: ../frontend/dist
```

如果前面还有 Nginx / 宝塔反代，把面板继续监听本机，由反代对外提供 HTTPS。

反代场景下必须把反代的出口地址写进 `security.trusted_proxy_cidrs`，否则审计日志里的来源 IP 和登录限流都会退化成反代自己的地址（所有人共用一个限流桶）：

```yaml
security:
  master_key_file: data/master.key
  trusted_proxy_cidrs:
    - 127.0.0.1
    - 10.0.0.0/8
```

不做反代、由面板直接对外时留空即可。

数据库中还没有用户时，打开登录页并输入用户名和密码。第一组通过校验的凭据会原子创建首位超级管理员并立即登录。系统不提供公开注册，也不创建默认账号。

### 登录前的访问范围

- 匿名 API 仅开放 `GET /api/v1/auth/status` 和 `POST /api/v1/auth/login`。保留首次初始化和登录失败限流。新环境应在开放外部访问前完成首位超级管理员初始化。
- 其他请求需要有效的会话 Cookie 或 `X-API-Key`。有效 Cookie 优先，无效 Cookie 会被清除，此时可使用同一请求提供的有效 API Key。匿名请求、过期会话和无效密钥统一收到纯文本 404。认证成功后仍会检查权限，权限不足返回 403。
- 浏览器匿名访问只可读取 `/`、`/index.html` 和登录页依赖的构建资源。面板启动时读取 `frontend/dist/asset-manifest.json`。部署时请完整复制新构建的 dist 目录并重启 Panel。反向代理应把 API 和前端静态资源都交给 Panel，避免直接托管整个 assets 目录或缓存已认证响应。
- WinApp 更新检查和下载已改为复用登录会话。先通过旧面板发布新版 WinApp，再升级 Panel 和 Web 前端。升级后仍使用旧版的客户端需要手动安装新版。

### 登录防护

- 同一账号连续输错 3 次密码进入 60 秒冷却；冷却结束后继续输错进入 5 分钟临时冻结；临时冻结结束后仍然输错则永久冻结，只有超级管理员可以解冻。
- 同一来源 IP 在 10 分钟内失败 20 次会被整体限流 10 分钟，用来阻挡换着用户名猜密码。
- 永久冻结的账号不能被自助恢复。超级管理员可以在「用户」页面点「解除登录冻结」，也可以在服务器上离线解锁：

```bash
./prism-panel --config /www/PrismPanel/panel/panel.yaml --unlock-user <用户名>
```

### 审计与告警

- 所有写操作都会写审计日志，记录操作人、来源 IP、User-Agent、认证方式（面板登录 / API KEY）和客户端类型。
- 总览和顶部铃铛只统计近 7 天未确认的「严重」告警，例如删除用户、修改权限、重置密码和变更 OP。确认后告警从待处理列表移除，用户日志保留原始记录。
- 「警告」只在右上角「用户日志」中标注，无需确认。升级前的警告也不计入待处理数量。「只看告警」可同时筛选警告和严重记录。
- 审计日志保留普通操作 180 天、高风险操作 720 天。独立告警表也按 720 天的长期保留窗口定期分批清理。
- 控制台命令会记录全文，但 `/login`、`/register` 这类带密码的命令会自动脱敏。

## 3. 部署 prism-sessiond

prism-sessiond 必须先于守护进程部署，并且注册成开机自启的系统服务。它和守护进程使用本机协议通信，不是守护进程的子进程。

### Linux

把二进制放到固定目录，例如 /usr/local/bin/prism-sessiond，然后安装服务：

```bash
sudo install -m 0755 prism-sessiond /usr/local/bin/prism-sessiond
sudo /usr/local/bin/prism-sessiond --config /etc/prism-sessiond/sessiond.yaml install
```

install 会：

1. 写入 /etc/systemd/system/prism-sessiond.service
2. 执行 systemctl daemon-reload
3. 执行 systemctl enable --now prism-sessiond

因此不需要再手动执行一次 prism-sessiond 来启动服务。

默认配置：

```yaml
listen: /run/prism-sessiond/session.sock
state_dir: /var/lib/prism-sessiond
token_file: /etc/prism-sessiond/token
orphan_timeout_seconds: 180
```

首次启动会自动创建配置和 token。token 文件权限是 0600，只给本机守护进程和前台客户端读取。

查看状态：

```bash
systemctl status prism-sessiond
journalctl -u prism-sessiond -f
```

卸载：

```bash
sudo /usr/local/bin/prism-sessiond uninstall
```

### Windows

把 prism-sessiond.exe 放到固定目录后执行：

```bat
prism-sessiond.exe --config "%ProgramData%\PrismPanel\sessiond\sessiond.yaml" install
```

它会创建并启动名为 prism-sessiond 的 Windows 服务，开机自动启动。

默认路径：

```text
%ProgramData%\PrismPanel\sessiond\sessiond.yaml
%ProgramData%\PrismPanel\sessiond\session.sock
%ProgramData%\PrismPanel\sessiond\token
%ProgramData%\PrismPanel\sessiond\state
```

Windows 上的 session.sock 实际是本机 TCP 端口文件，协议与 Linux Unix socket 相同。

### 前台手动管理

服务启动后，管理员可以再开一个前台客户端：

```bash
prism-session
```

或指定配置：

```bash
prism-session --config /etc/prism-sessiond/sessiond.yaml
```

前台布局是一列服务器列表：

- 上下方向键选择
- 回车进入该会话终端
- Esc 退出当前会话，回到列表
- q 退出前台

只列出会话、不进入 TUI：

```bash
prism-session list
```

## 4. 部署守护进程

守护进程部署在运行 Minecraft / 代理服的节点上。它只连接本机 prism-sessiond，不再自己拉起游戏进程。

### Linux 示例

```bash
mkdir -p /www/PrismPanel/daemon
cd /www/PrismPanel/daemon
./prism-daemon --config /www/PrismPanel/daemon/daemon.yaml
```

宝塔 Go 项目也可以继续用现有启动脚本，例如：

```bash
cd /www/PrismPanel/daemon
nohup /www/PrismPanel/daemon/prism-daemon &>> /www/wwwlogs/go/prism_daemon.log &
echo $! > /var/tmp/gopids/prism_daemon.pid
```

首次启动会生成：

- daemon.yaml
- data/secret.json

查看节点令牌：

```bash
./prism-daemon --show-secret
```

重置令牌：

```bash
./prism-daemon --reset-secret
```

重置令牌不会改变稳定节点 ID，但所有使用旧令牌的面板都会认证失败。

最小配置示例：

```yaml
server:
  listen: 0.0.0.0
  port: 24444
  public_url: https://node.example.com:24444

storage:
  data_dir: data

process:
  console_buffer_lines: 2000
  shutdown_timeout_seconds: 90
  session_orphan_timeout_seconds: 180
  session_socket: /run/prism-sessiond/session.sock
  session_token_file: /etc/prism-sessiond/token
```

Windows 默认连接：

```yaml
process:
  session_socket: C:\ProgramData\PrismPanel\sessiond\session.sock
  session_token_file: C:\ProgramData\PrismPanel\sessiond\token
```

这两个路径必须和 prism-sessiond 的 listen、token_file 一致。守护进程启动服务器时，会向 prism-sessiond 发送 session.start；关闭守护进程时只会断开控制连接，不会主动停止游戏进程。

如果 prism-sessiond 未启动，守护进程可以自己起来，但启动服务器会失败，并提示无法连接会话管理器。

### 删除子服并保留文件

在服务器详情页选择「删除」并输入服务器组名称。独立服只停止自身，镜像组会停止该组所有实例。操作沿用 `server.delete` 权限。

1. 正在执行的启动、停止和部署会先完成。删除期间阻止新的启动和自动重启。
2. 对运行中的实例发送配置的停服命令，最多等待 `stop_timeout_seconds`。超时后按原有停服策略强制结束进程树，未保存的进度可能丢失。
3. 确认全部实例已退出后，仅删除 daemon 数据目录下的 `servers/<server_id>.json` 和内存注册。不会清空工作目录、镜像源、存档或插件。
4. 无法确认进程已退出，或配置文件无法移除时，保留服务器组注册并返回错误。已停下的实例保持停止，排除故障后可再次删除。

### 文件同步任务

面板在内存中保留最近 24 小时内完成的最多 100 个任务，定期清理，进行中的任务不受影响。重试时源文件已消失会标记为失败。首次列出目录失败可重试整个任务。

## 5. 面板连接守护进程

登录面板后进入“节点”，填写：

- 节点名称
- 完整 HTTP 或 HTTPS 连接 URL，例如 http://192.168.1.20:24444
- daemon 节点令牌
- 可选公网 URL

连接关系是多对多：

- 一个面板可以连接多个守护进程
- 一个守护进程也允许被多个面板同时连接

面板保存节点后会持续重连。连接测试是可选操作，离线或令牌错误的节点也可以先保存。

如果守护进程前面有 Nginx / 宝塔反代，需要把反代的真实来源 CIDR 加到 daemon 的 security.trusted_proxy_cidrs。不要使用 0.0.0.0/0。

## 6. 手动更新守护进程

更新守护进程时，按这个顺序：

1. 确认 prism-sessiond 仍在运行。
2. 替换 prism-daemon 二进制。
3. 重启守护进程，例如宝塔停止后再启动，或 kill 后再执行原来的启动命令。

守护进程收到关闭信号后会断开会话控制连接。新守护进程启动后会向 prism-sessiond 查询现有会话并重新接管。控制连接意外中断时会显示「恢复连接中」并重试接管，原进程退出前请勿手动重复启动。

注意：

- 在无人接管超时之前完成守护进程更新，并逐实例检查接管状态。浏览器或面板断开本身不会触发此超时。
- 不要在更新守护进程时停止 prism-sessiond。
- prism-sessiond 运行期间，若会话持续无人接管，按 daemon 的 `session_orphan_timeout_seconds` 或 sessiond 的 `orphan_timeout_seconds` 触发回收，默认 180 秒。会先请求正常停服，等待停服超时后仍无人接管才会强制结束。

更新 prism-sessiond 时建议先正常停止游戏实例，再替换服务。会话服务重启后会从 `state_dir/sessions` 核实仍存活的进程，原标准输入管道无法重建。此时普通命令会提示输入不可用，停服会先请求操作系统终止进程。完整控制台功能需要重启该实例。

## 7. 推荐启动顺序

1. 启动 MySQL。
2. 启动 prism-sessiond 系统服务。
3. 启动 prism-daemon。
4. 启动 prism-panel。
5. 在面板中添加节点并填写守护进程 URL 和令牌。

本机自检：

```bash
prism-session list
./prism-daemon --show-secret
```

如果 prism-session list 能列出会话，说明会话管理器正常；如果面板节点显示在线，说明面板已经连上守护进程。
