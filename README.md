[English](README.en.md) | 中文

# SockNet

[![CI](https://github.com/chinadongnet/SockNet/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/chinadongnet/SockNet/actions/workflows/ci.yml?query=branch%3Amain)
[![Release](https://img.shields.io/github/v/release/chinadongnet/SockNet?sort=semver)](https://github.com/chinadongnet/SockNet/releases/latest)

一个带图形界面的**多线路网络协议转换应用**。每条线路 = 一个上游（SSH 隧道 / SOCKS5 / 直连 / 线路组 / 链式代理）+ 一个独立的本机代理端口（**HTTP 与 SOCKS5 共用同一端口**，按首字节自动识别协议）+ 一块可选的独立**虚拟网卡**（全局代理）。可整体「全部启动」，也可单条启停；每条线路连上后显示其**公网出口 IP** 并可**测速**。

> Go 网络核心 + Wails v2（Svelte + TypeScript）桌面前端。Windows 优先，架构跨平台。

---

## 功能

- **多线路并行**：配置多个上游，每个映射到不同的本地代理端口；端口、虚拟网卡名/IP 互不冲突（保存时校验）。
- **上游三种**：
  - **SSH 隧道**：提供服务器 IP、账户、以及**密码或私钥（证书）**，通过 SSH 连接直接转发（等价 `ssh -D` 动态转发），服务器无需另装 SOCKS5。可选主机指纹 `SHA256` 校验防中间人。私钥支持 PEM 内容或本地文件路径，可带 passphrase。
  - **SOCKS5**：连接已有 SOCKS5 代理，可选用户名/密码（RFC 1929）。
  - **直连**：不经远程服务器，把**本机自身的网络出口**发布为代理。配合下面的「出口网卡」，多网卡/多宽带机器可为每块网卡各建一条直连线路，同时对外输出多个走不同物理链路的代理。直连线路不可开启虚拟网卡（默认路由会把它自己的出站流量绕回网卡形成回环，配置校验会拦截）。
- **线路组（加速/容灾）**：把多条已配置线路聚合成一条虚拟线路，三种策略——**故障转移**（按优先级顺序，失败自动切换并进入冷却）、**竞速**（每个连接并发拨号、最快者胜出）、**负载均衡**（连接轮转分配）。组本身也有独立代理端口/虚拟网卡。
- **链式代理（多级跳板）**：把多条已配置线路**串联**成一条虚拟线路，流量依次经**第 1 跳 → 第 2 跳 → …**出去，最后一跳落地（如 `直连网卡A → SSH 跳板 → SOCKS5 落地`）。顺序即跳序，可上下调整；跳板复用被引用线路的服务器与凭据。用后一跳的握手承载在前一跳的传输之上实现，对代理层透明。链是**串联**：任一跳不可用则整链不通（与线路组的容错并联相反）。**整链出口网卡**：链有一个「出口网卡」选项，作用于**第 1 跳**（唯一从本机物理拨出的一跳），多网卡机器可指定整条链从哪块网卡出去；留空则沿用第一跳线路自身的网卡设置。**直连线路只能作第 1 跳**；链与组可互相嵌套（保存时做引用环检测）。每一跳可**测速**（测到该跳为止的**累计速度**，即经过前面各跳的真实路径——对比相邻两跳即可看出是哪一跳拖慢），整条链可**整体测速**（端到端）与查看出口 IP，均无需线路处于运行态。这些测速为独立探测，不经过运行中的本地端口，故不出现在日志里。**UDP 不经链路**（全局模式下仅 DNS 以 DNS-over-TCP 通过，其余 UDP 回退 TCP）。
- **认证账户（凭据复用）**：在「设置 · 认证账户」里统一维护可复用的登录凭据（用户名 + 密码 / 证书），可指定一个**默认账户**。配置线路时下拉选用，同一把 SSH 密钥/密码配置一次即可被多条线路共享；改一处、多线路生效。密钥型账户可不设用户名，由各线路各自填写登录名。
- **本地代理：HTTP 与 SOCKS5 共用一个端口**：按连接首字节自动识别——`0x05` 交给 SOCKS5 服务端（RFC 1928，CONNECT），其余走 HTTP 代理（HTTPS **CONNECT** 隧道 + 普通 **HTTP** 转发）。无需额外端口配置，两种协议共用同一套本地认证与流量统计。
- **上游出口网卡选择**（`upstream.localIP`）：多网卡机器可指定「连接上游」走哪块本地网卡（TCP 拨号与 SOCKS5 UDP ASSOCIATE 均绑定），默认按系统路由表自动选择。
- **监听地址可配置**：每条线路可选「仅本机 / 局域网（`0.0.0.0`）/ 指定 IP」，对局域网开放时界面会提示开启本地认证。
- **虚拟网卡 / 全局模式（Windows）**：为线路创建一块 TUN 虚拟网卡（Wintun + gVisor 用户态协议栈），把本机流量路由进去经上游转发，无需给每个程序单独设代理。每条线路有**独立的协议栈与 dialer**，多网卡可同时指向不同上游。路由接管可自动或手动。
- **公网出口 IP 显示 + 测速**（下行 Mbps / 延迟），每线路独立。
- **仪表盘**：配置概览、各线路网络状态与出口 IP，以及**可复制的本机代理地址**（点按钮复制，或选中后 Ctrl+C）。还包括：
  - **本机网卡一览**：列出本机所有网卡及其 IPv4/IPv6 地址（含掩码位数），点地址即复制；未启用与回环网卡也会列出并标注。
  - **一键测速**：对所有运行中的线路依次测速（串行，避免互相抢带宽），显示下行 Mbps 与延迟；也可单条测。
  - **一键复制全部代理**：可先选择用哪块网卡的 IP 替换地址（默认用线路自身的监听地址）、复制 HTTP / SOCKS5 / 两种都要；若线路没监听 `0.0.0.0`，会提示替换后的地址外部连不上。
- **统计**：对运行中线路的流量、连接、实时吞吐做汇总——总量 KPI、各线路流量占比、上游类型分布、线路明细。
- **详情统计（可开关，默认关闭）**：开启后按连接记录明细——时间、线路、协议、客户端、目标域名/端口/IP、URL、上下行字节、耗时与错误；「汇总」视图按目标（域名:端口）长期累计次数与上下行流量（不随明细环汰旧丢失，种类数上限可设），可按次数、上下行、总流量或时间排序。记录仅存内存（明细上限 1000 条，满则汰旧），不落盘，退出即清空。含敏感浏览元数据，详见[安全说明](#安全说明)。
- 实时状态 / 流量 / 连接数 / 运行时长 / 日志。
- **配置导出 / 导入**：一键把全部线路导出为 JSON 备份文件，或从文件导入（导入后进入编辑态，核对/补全后再保存生效）。每条线路可加**备注**记录系统、已装服务、备用 IP 等信息。禁用的线路可作为「草稿」保存（无需先填凭据），方便当作服务器通讯录逐步补全。
- **便携配置**：`config.json` 存放在 exe 同级目录，随程序移动。
- **版本号与更新检查**：顶栏显示当前版本；启动时（可关）向 GitHub Releases 查询一次最新版本，有新版本则在顶栏高亮提示并可一键打开下载页。设置页「关于与更新」可手动检查、查看发布说明。
- **系统托盘（Windows）**：点「关闭」窗口最小化到右下角托盘，代理后台继续运行；托盘菜单实时显示各节点状态（运行中/已停止 + 监听地址，约每秒刷新），点击节点行即可启停，另有「全部启动 / 全部停止 / 显示主界面 / 退出」，单击图标恢复主窗口。

## 界面

主从式布局：左侧线路列表（状态一览），右侧选中线路的配置与实时状态，日志为可收起的抽屉。常用项直接可见，其余收进「高级设置」。

## 架构

核心引擎是纯 Go、无 UI 依赖、可独立测试。只有 `main.go` 和 `internal/app` 感知 Wails。

```
internal/
  core/            接口契约：Dialer / Upstream / PacketDialer / Connector / Events / State
    mixed/         同端口协议分流：嗅探首字节，0x05 → SOCKS5，其余 → HTTP
    httpproxy/     本机 HTTP 代理（CONNECT 隧道 + 转发 + 认证）
    socksproxy/    本机 SOCKS5 服务端（RFC 1928 CONNECT + RFC 1929 认证）
    upstream/      SSH / SOCKS5 / Direct / Group（故障转移·竞速·负载均衡）/ Chain（多级跳板串联）上游实现
    stats/         原子计数 + 活动连接注册表（优雅停用）
    flowlog/       详情统计：逐连接明细的有界环形缓冲（可开关，仅内存）
    tunstack/      虚拟网卡：Wintun 设备 + gVisor 协议栈 + 路由配置（Windows）
  engine/          单线路生命周期（Engine）+ 多线路管理（Supervisor）
  config/          配置结构 / 校验 / 便携持久化 / v1→v2 迁移 / 凭据封装
  secrets/         系统凭据保管库（Windows 凭据管理器，advapi32 Cred*）
  logging/         有界日志环形缓冲 + 按线路前缀
  version/         版本号（构建时可用 -ldflags 覆盖）+ 语义化版本比较
  update/          GitHub Releases 版本检查（只读，不下载不安装）
app/               Wails 绑定层 + 事件适配器（唯一的 Wails 依赖处）
frontend/          Svelte + TypeScript 界面
cmd/mocksocks5/    测试用本地 SOCKS5 服务
```

**出站方向**：关键抽象 `core.Upstream` 只是一个具名、可探活的 `Dialer`；HTTP 代理、SOCKS5 服务端与虚拟网卡的所有出站拨号都走它，因此五类上游（SSH / SOCKS5 / 直连 / 线路组 / 链式代理）与全局模式共用同一条路径。SSH 隧道通过 `direct-tcpip` 通道拨号，对代理层完全透明；会话型上游实现 `Connector`，启动时即建连并校验认证；线路组本身也实现 `Upstream`，所以「组」对上层与单条线路无差别。**链式代理**同理：它把前一跳作为后一跳的底层拨号器注入（SOCKS5 的 forward dialer / SSH 的 TCP 传输），构造期即把各跳串好，运行时只需委托最后一跳，对代理层零额外开销。

**入站方向**：每条线路只 `net.Listen` 一个端口，交给 `mixed.Listener` 包装。它嗅探每个连接的首字节后分流——`0x05`（SOCKS5 版本号，不可能是 HTTP 方法首字母）交给 `socksproxy`，其余通过 `Accept` 交给 `http.Server`。因此一个端口同时服务两种协议，且两侧复用同一份本地认证、流量统计与优雅停止逻辑。

## 构建与运行

前置：**Go 1.25+**、**Node 20+**、[Wails CLI](https://wails.io/)、Windows 自带 WebView2。

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.13.0

wails dev            # 开发（热重载）
wails build          # 产出 build/bin/SockNet.exe（当前架构）
go test ./...        # 核心引擎测试（无需外部依赖）

wails build -platform windows/amd64   # x64
wails build -platform windows/arm64   # ARM64（如 Snapdragon X / SQ 系列设备）
```

> 发布同时提供 **windows-amd64** 与 **windows-arm64** 安装包。虚拟网卡所需的 `wintun.dll` **必须与 exe 架构一致**（发布包已内置对应版本），详见 [third_party/wintun](third_party/wintun/README.md)。

> 依赖锁定：`tun2socks/v2 v2.6.0` + 兼容版 gVisor，配合 Go 1.25。构建时设 `GOTOOLCHAIN=local` 避免自动下载新工具链。

## 使用

1. 打开 `SockNet.exe` → 左侧「+ 添加线路」。
2. 选上游类型（SSH / SOCKS5 / 线路组 / 链式 / 直连），填服务器地址；SSH 填账户 + 密码或「证书（私钥）」。点「测试上游」验证。**直连**不需要服务器：把本机（可指定某块网卡）的网络出口直接发布为代理，多网卡/多宽带机器可为每块网卡各建一条直连线路，同时输出多个代理。**链式**不填服务器：按顺序选已配置线路作为多级跳板（第 1 跳 → 第 2 跳 → …），可上下调整顺序、逐跳单点测速。
3. 设本地代理端口（默认 18080，多线路自动递增）。虚拟网卡默认关闭，需要全局代理再开启。
4. 点该线路「启动」或顶部「全部启动」→ 把浏览器/程序的代理指向 `http://127.0.0.1:<端口>`（HTTP）或 `socks5://127.0.0.1:<端口>`（SOCKS5，同一端口自动识别协议）。
5. 连上后查看**公网出口 IP** 并「测速」。

### 虚拟网卡 / 全局模式（Windows）

**前置条件（缺一不可）：**
1. **以管理员身份运行** `SockNet.exe`（创建网卡 + 改路由）。
2. exe 同级目录放 **`wintun.dll`**，且**架构必须与 exe 一致**（amd64 exe 配 amd64 DLL，arm64 配 arm64；发布包已内置对应版本）——见 [`third_party/wintun/README.md`](third_party/wintun/README.md)。

- **自动接管路由**（默认）：分配网卡 IP/DNS，加旁路路由排除上游服务器（防回环），再用 `0.0.0.0/1`+`128.0.0.0/1` 把默认路由指向网卡；停止即恢复。
- **手动模式**：只建网卡与协议栈，**不执行任何 netsh / PowerShell / route**，把要执行的命令显示在「路由步骤」里由你手动执行。
- **TCP 全量**代理。**UDP**：SOCKS5 上游经 **UDP ASSOCIATE** 全量转发（QUIC/HTTP3、游戏等可用）；SSH 协议不支持 UDP 转发，仅 DNS 以 DNS-over-TCP 通过，其余 UDP 回退 TCP。**DNS** 一律经上游解析（UDP 中继或 DNS-over-TCP）。

## 配置文件

`config.json` 位于 **exe 同级目录**（便携）。顶层为 `{ version, instances[], logLevel, credentials[], defaultCredentialId, encryptCredentials, detailStats }`，每个 instance 含 `note / upstream / listen / tun`。**该文件可能含 SSH 私钥/密码，已在 `.gitignore` 中排除，切勿提交或分享。**

常用字段：

| 字段 | 说明 |
|---|---|
| `upstream.type` | `ssh` / `socks5` / `direct` / `group` / `chain` |
| `upstream.localIP` | 连接上游时绑定的本地网卡 IP；空 = 自动（按系统路由表） |
| `upstream.memberIds` + `strategy` | 线路组成员与策略（`failover` / `race` / `roundrobin`） |
| `upstream.memberIds`（`type=chain`） | 链式代理的**有序**跳板线路（数组顺序 = 跳序）；不使用 `strategy` |
| `upstream.localIP`（`type=chain`） | 整链出口网卡：应用到第 1 跳的本地绑定；空 = 沿用第一跳自身设置 |
| `upstream.credentialId` | 引用 `credentials[]` 中的认证账户 |
| `listen.host` | `127.0.0.1`（仅本机）/ `0.0.0.0`（局域网）/ 指定网卡 IP |
| `listen.auth` | 本地代理认证；`null` = 关闭。HTTP 与 SOCKS5 共用 |
| `detailStats` | 详情统计开关，默认 `false`（顶层，全局生效） |
| `detailSummaryMax` | 汇总累计的目标（域名:端口）种类数上限；`0`/缺省 = 10000，最高 500000（顶层） |
| `disableUpdateCheck` | 关闭启动时的 GitHub 版本检查，默认 `false`（顶层） |
| `speedTestURL` / `ipCheckURL` | 自定义测速下载地址 / 出口 IP 查询地址（顶层，空 = 内置默认，按序回退）；国内出口访问不了默认目标时可填域内地址 |

**导出 / 导入**：顶栏「导出」把当前配置写成 JSON 文件（含明文凭据，是完整备份，请妥善保管）；「导入」从 JSON 文件读入并载入编辑态，核对后点「保存」生效。格式示例见 [`examples/config.example.json`](examples/config.example.json)（含 SSH / SOCKS5 / 直连 / 线路组 / 链式代理五种上游、局域网监听 + 本地认证，及一个被引用的认证账户；该文件有单测保证与当前 schema 一致）。

## 测试脚本

[`scripts/test-proxies.ps1`](scripts/test-proxies.ps1) 读取同目录的 `config.json`，逐条通过本地 HTTP 代理测试出口公网 IP 与延迟。**把它复制到 exe 同级目录**（与 `config.json` 一起）再运行：

```powershell
Copy-Item scripts\test-proxies.ps1 build\bin\

cd build\bin
.\test-proxies.ps1          # 出口 IP + 延迟
.\test-proxies.ps1 -Speed   # 额外测下行 Mbps
.\test-proxies.ps1 -Timeout 30
```

依赖 Windows 自带的 `curl.exe`。脚本会遍历配置里的**每条**线路（含未启用的），未启动的线路会显示「失败」，属正常。

## 安全说明

- 默认配置（含密码/私钥）以明文 JSON 存于 exe 目录，与 clash/v2ray 等同类工具一致；请妥善保管，勿提交到版本库（已默认忽略）。
- **凭据加密存储**（左侧栏开关）：开启后密码/私钥/passphrase 写入 **Windows 凭据管理器**（当前用户 DPAPI 加密），`config.json` 中仅保留 `@wincred` 占位符；大私钥自动分块存储。注意开启后配置不再可整体便携迁移（凭据跟随 Windows 用户）。
- 本地代理默认仅监听 `127.0.0.1`；可在线路的「监听地址」中改为局域网（`0.0.0.0`）或指定网卡 IP，对外开放时建议开启本地代理认证。
- **详情统计默认关闭**：开启后按连接记录访问的域名/URL 等敏感浏览元数据。明细只存内存（上限 1000 条）；「汇总」另按目标（域名:端口）长期累计连接次数与流量（不含 URL/客户端，种类数上限默认 10000、最高 50 万，内存占用远低于 500MB）。两者都不写入磁盘，退出即清空，可随时在统计页「清空」。
- 需注意：**日志面板独立于该开关**，代理运行时始终会把目标主机写入内存日志环（上限 1000 条）用于排障；完整 URL 的**路径与查询参数**仅在开启详情统计时才写入日志。两者都不落盘，用日志面板的「清空」可一并清除后端留存。
- SSH 主机指纹默认不校验（会告警）；填入 `SHA256:` 指纹可防中间人。
- **更新检查**：启动时向 GitHub 的**公开 Releases API**（[GitHub REST API · Releases](https://docs.github.com/rest/releases/releases#get-the-latest-release)）发起一次匿名 HTTPS GET：

  ```
  GET https://api.github.com/repos/chinadongnet/SockNet/releases/latest
  Accept: application/vnd.github+json
  User-Agent: SockNet/<版本号>
  ```

  只读取响应里的 `tag_name`（版本号）、`html_url`（发布页）、`body`（发布说明，截断至 4000 字）、`published_at`，与本机版本做语义化比较。**不发送任何配置、线路信息或使用数据**，不携带 token（匿名请求，GitHub 对未认证请求按来源 IP 限流 60 次/小时，本应用每次启动最多 1 次）；对方能看到的仅是任何 HTTP 请求都会暴露的来源 IP 与上面那行 User-Agent。检查只读，**不会下载或安装任何文件**——升级由你点开发布页手动完成。请求不经过 SockNet 自己的代理线路（走 Go 默认传输层，即遵循 `HTTP_PROXY`/`HTTPS_PROXY` 环境变量，没设就是本机直连）。可在设置页「关于与更新」关闭（配置字段 `disableUpdateCheck`），关闭后仍可手动检查。端点定义见 [`internal/update/update.go`](internal/update/update.go)。

## 路线图

- [x] SSH / SOCKS5 → 本机 HTTP 代理（CONNECT + 转发 + 认证）
- [x] SSH 密码 / 私钥（证书）认证、主机指纹校验
- [x] 多线路：每线路独立 HTTP 代理端口
- [x] 虚拟网卡 / 全局模式（Windows，TCP + DNS）；每线路独立网卡
- [x] 公网出口 IP 显示 + 测速
- [x] 多线路 fallback / 竞速 / 负载均衡（线路组）
- [x] 全局模式 UDP 全量支持（SOCKS5 上游，UDP ASSOCIATE）
- [x] 凭据加密存储（Windows 凭据管理器，可选）
- [x] 本地代理同端口支持 SOCKS5（CONNECT，与 HTTP 共用端口/认证）
- [x] 上游出口网卡选择（多网卡机器指定连接上游走哪块网卡）
- [x] 直连线路：本机网络（按网卡）直接输出为 HTTP/SOCKS5 代理
- [x] Windows ARM64 原生发布包
- [x] 详情统计：逐连接目标 / URL / 字节明细（可开关，默认关闭）
- [x] 链式代理：多条线路串联成多级跳板（每跳单点测速 + 整链测速，链/组可嵌套）

## 更新日志

见 [CHANGELOG.md](CHANGELOG.md)；各版本安装包见 [Releases](https://github.com/chinadongnet/SockNet/releases)。

## 许可

[MIT](LICENSE)
