# 基岩版 Addon 自动打包分发：完整方案

> 打包规则源自 `BE_ClientMods\打包审核用mod.py`
> 网易接口源自 `MCDevManager`（Kotlin）的登录 / 上传 / 审核实现
> 部署目标：`velocity\plugins\Geyser-Velocity\packs\{BehaviorPacks,ResourcePacks,OptionalResourcePacks}`
>
> 本文是方案，不含代码改动。

---

## 0. 全链路

```
GitHub push ──webhook──> 面板
   ├─ 1. 下载仓库（GitHub zipball API，不需要 git）
   ├─ 2. 扫描 mod/pack，读 manifest.json 判定行为包/资源包
   ├─ 3. 打 review.zip（审核用） 和 server.zip（服务器用）
   ├─ 4. 登录网易开发者平台（账号密码，独立于现有模块）
   ├─ 5. review.zip → 上传 → 提交审核（资源 ID A）
   ├─ 6. server.zip → 上传（资源 ID B，secure=true）
   ├─ 7. 每 5s 轮询加密状态
   ├─ 8. 下载加密后的包
   └─ 9. 部署进 Geyser：BehaviorPacks / ResourcePacks / OptionalResourcePacks
```

---

## 1. 打包规格（已完全确定）

### 1.1 仓库约定

```
<repo root>/
├── optional_resource_packs.json   ← 【新增】可选资源包 UUID 列表
├── .py2mcp/
│   ├── db/  level.dat  level.dat_old  levelname.txt     ← review 包模板
│   └── mcp/<script名>.mcp                                ← 替换脚本目录
├── <mod>/<pack>/manifest.json     ← 扫描目标（两层）
└── MaterialPacks/                 ← 无 manifest，自动忽略
```

当前实测：10 个 mod → 19 个包（10 行为包 + 9 资源包）。

`optional_resource_packs.json`（新建）建议格式：

```json
{
  "uuids": [
    "9689e519-6b4d-4ac8-b2cd-5e7a75c9cb9a"
  ]
}
```

### 1.2 类型判定

读 `manifest.json` 的 `modules[].type`：
- 只有 `data` → 行为包
- 只有 `resources` → 资源包
- 两者都有 / 都没有 → 跳过并记录

### 1.3 `review.zip`

```
behavior_packs/<包名>/...
resource_packs/<包名>/...
db/  level.dat  level.dat_old  levelname.txt      ← 从 .py2mcp 复制
```
无外层 `review/` 目录；复制后递归删除 `.zip`/`.mcp`。

### 1.4 `server.zip`

```
BehaviorPacks/<包名>.mcpack|zip
ResourcePacks/<包名>.mcpack|zip
```
行为包含 `modMain.py` 的脚本目录 → 用 `.py2mcp/mcp/<目录名>.mcp` 替换；替换过则后缀 `.zip`，否则 `.mcpack`。

两条细节：同名包加 `_1/_2`；复制后删 `.zip`/`.mcp`。

---

## 2. 网易开发者平台接口（从 MCDevManager 提取）

### 2.1 域名与常量

| 用途 | 地址 |
| --- | --- |
| 登录 | `https://dl.reg.163.com/` |
| 开发者平台 API | `https://mc-launcher.webapp.163.com/` |
| 文件上传 FP | `https://fp.ps.netease.com/` |
| 会话 Cookie | `NTES_SESS` |

登录参数常量：`pkid=kBSLIYY`、`pd=x19_developer`、`pkht=mcdev.webapp.163.com`、`channel=0`、`topURL=https://mcdev.webapp.163.com/#/login/`

### 2.2 登录（4 步 + 2 种加密 + VDF 计算）

所有请求体都是 `{"encParams": SM4(json)}`，SM4 = **ECB 模式 + PKCS7 填充，密钥 hex，输出 hex**。
密钥常量：`BC60B8B9E4FFEFFA219E5AD77F11F9E2`。

| 步 | 接口 | 请求体（加密前） | 返回 |
| --- | --- | --- | --- |
| 1 | `POST dl/zj/mail/ini` | `{pd, pkid, pkht, channel, topURL, rtid}` | `{ret, capId, pv, capFlag}` |
| 2 | `POST dl/zj/mail/powGetP` | `{pkid, pd, un, channel, topURL, rtid}` | `{ret, pVInfo:{sid, hashFunc, needCheck, args:{mod,t,puzzle,x}, maxTime, minTime}}` |
| 3 | `POST dl/zj/mail/gt` | `{un, pd, pkid, channel, topURL, rtid}` | `{ret, tk}` |
| 4 | `POST dl/zj/mail/l` | `{un, pw, pd, l:0, d:10, t, tk, pwdKeyUp:1, pkid, domains:"", pvParam, channel, topURL, rtid}` | `{ret}` + Set-Cookie `NTES_SESS` |

- `rtid`：32 位随机字符串（大小写字母 + 数字）
- `pw`：**RSA PKCS#1 v1.5 加密后 base64**，公钥常量见下
- `pvParam`：VDF 计算结果（见 2.3）

RSA 公钥（base64 DER）：
```
MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQC5gsH+AA4XWONB5TDcUd+xCz7ejOFHZKlcZDx+pF1i7Gsvi1vjyJoQhRtRSn950x498VUkx7rUxg1/ScBVfrRxQOZ8xFBye3pjAzfb22+RCuYApSVpJ3OO3KsEuKExftz9oFBv3ejxPlYc5yq7YiBO8XlTnQN0Sa4R4qhPO3I2MQIDAQAB
```

### 2.3 VDF 计算（防机器人的工作量证明）

```
x = args.x, mod = args.mod（均为 hex 大数）, t = args.t
循环：x = x² mod mod，计数 count++
直到 count >= t 且 耗时 >= minTime，或耗时 > maxTime
sign = murmurHash3("runTimes=<count>&spendTime=<ms>&t=<count>&x=<xHex>", seed=count)
args 字段 = {"x":"<xHex>","t":<count>,"sign":"<sign>"}
```

MurmurHash3（32 位 x86 变体）内置实现，约 40 行。

### 2.4 文件上传

1. `GET mc-launcher.webapp.163.com/filepicker/file_token?file_type=zip_package&secure=true` → `{token}`
   - token 形如 `Policy <sig>:<base64-json>`，base64 解出来的 json 里有 `url`（实际上传地址）
   - **zip 用 `file_type=zip_package`、`secure=true`**（图片是 `png`、视频是 `video`）
2. `POST <policy 里的 url>`，`multipart/form-data`：
   - 普通字段 `Authorization` = 上一步的 token
   - 文件字段名 **`fpfile`**，带 `filename` 和 `Content-Type: application/zip`
3. 响应：
   - 响应头 **`x-ntes-signature`** = 签名
   - 响应体是 HTML，真正的 JSON 在 `<textarea>...</textarea>` 里
   - 最终回执 = `{body: textarea内容, file_type, sign}`

> `secure=true` 是否是"触发平台加密"的开关，需要跟平台行为对照确认。

### 2.5 提交审核

```
PUT mc-launcher.webapp.163.com/items/categories/pe/{item_id}/apply_review
Body: {
  "apply_review_text": "",
  "conflict_notify": 1,
  "conflict_notify_type": [1],
  "is_check_apply": false
}
```

相关接口：
- `POST items/categories/pe/{item_id}/update` — 更新作品（挂上新 zip）
- `GET items/categories/pe/{item_id}` — 详情（含 `force_encrypt`、资源信息）
- `PUT items/categories/pe/{item_id}/online` — 上架
- `GET items/categories/pe/{item_id}/feedback` — 审核反馈

---

## 3. Geyser 部署

```
packs/
├── BehaviorPacks/            ← 行为包
├── ResourcePacks/            ← 资源包（除非在可选列表里）
└── OptionalResourcePacks/    ← 可选资源包
```

**可选判定**：读包内 `manifest.json` 的 `header.uuid`，命中仓库根目录 `optional_resource_packs.json` 的列表 → 放 `OptionalResourcePacks/`。
加密后 json 仍可读，所以这一步可以在部署时直接做。

> 兜底：如果哪天加密后 manifest 真的读不出来，打包阶段产出的 `文件名 → uuid/类型` 映射表可以直接复用（面板本来就逐个读过 manifest）。

---

## 4. 面板方案

### 4.1 新增包

```
panel/internal/ghbuild/          ← 流水线
├── fetch.go      GitHub zipball 下载 + 安全解压
├── collect.go    mod/pack 扫描、类型判定
├── review.go     review 包组装
├── server.go     server 包组装（.mcp 替换）
├── pack.go       zip 打包
└── worker.go     状态机 + 串行队列

panel/internal/netease/          ← 网易平台客户端
├── sm4.go        SM4 ECB/PKCS7（自实现，约 200 行，零依赖）
├── rsa.go        RSA PKCS1v15 + base64
├── vdf.go        大数模平方 + MurmurHash3
├── login.go      4 步登录 + Cookie 会话 + 过期重登
├── upload.go     file_token + multipart 上传 + 顺带解析 textarea/signature
├── review.go     更新作品 + 提交审核
└── encrypt.go    加密状态轮询 + 下载（接口待定）
```

### 4.2 状态机

```
QUEUED → FETCHING → COLLECTING → PACKAGING → UPLOADING → REVIEWING → ENCRYPTING → DOWNLOADING → DEPLOYING → SUCCEEDED
                                                                                                    ↘ FAILED
```

### 4.3 面板页面要配的东西

| 配置项 | 说明 |
| --- | --- |
| GitHub 仓库 + Token + Webhook secret + 分支 | 触发源 |
| **网易账号 + 密码** | **独立新账号，不复用网络游戏模块的**；AES-GCM 加密存库（照抄 `netgames/state.go:200` 的封存方式） |
| **资源 ID A（审核用）** | review.zip 走这个 |
| **资源 ID B（加密用）** | server.zip 走这个 |
| Geyser 部署目标（节点 / 实例 / `packs` 相对路径） | 复用 daemon 文件 API |
| 可选资源包 | 读仓库根目录的 `optional_resource_packs.json` |

---

## 5. 实现风险与工作量

| 项 | 风险 | 说明 |
| --- | --- | --- |
| SM4 自实现 | 低 | 标准明确，可对拍 MCDevManager |
| VDF | 低 | `math/big` 直接写，注意 minTime/maxTime 边界 |
| 登录风控 | **中** | 面板服务器 IP 与本地不同，可能触发风控/验证码；需要观察 |
| 账号密码落库 | **中** | 必须加密 + 不回显；审计日志里不能出现 |
| session 过期 | 低 | Cookie 失效就重登；注意并发重登加锁 |
| 加密后 manifest | 低（已确认可读） | 保留映射表兜底 |
| zip 中文路径 | 低 | 统一 UTF-8 |
| Geyser 文件占用 | 中 | 先写临时名再改名；必要时提示重启 |
| webhook 公开端点 | **中高** | 强制 HMAC + Delivery 去重 + 分支过滤 |

---

## 6. 还差的信息

| # | 缺什么 | 阻塞程度 |
| --- | --- | --- |
| 1 | **加密完成后的下载接口**（你说稍后给） | 🔴 阻塞第 8 步 |
| 2 | **两个资源 ID 的确切语义**：ID A 是"服务器资源"用于审核？ID B 用于加密？两者是不是同一作品的两个 ID | 🟡 影响配置模型 |
| 3 | 加密状态查询接口（轮询哪个 URL、判定字段、预计耗时） | 🔴 阻塞第 7 步 |

其余全部已确定，可以开工。

---

## 7. 落地顺序

| 阶段 | 内容 | 依赖待定接口 |
| --- | --- | --- |
| P1 | GitHub 拉取 + 打包（review.zip / server.zip），本地产物对比 Python 结果 | 否 |
| P2 | 网易登录（SM4/RSA/VDF）+ 会话管理 | 否 |
| P3 | 上传 zip + 提交审核（资源 ID A） | 否 |
| P4 | server.zip 上传加密（资源 ID B）+ 轮询 + 下载 | **是** |
| P5 | 部署进 Geyser（含 OptionalResourcePacks 分流） | 否 |
| P6 | webhook 自动触发 | 否 |

P1/P2/P3/P5/P6 都不依赖尚缺的接口，可以先做。
