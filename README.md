[English](README.en.md) | 中文

# SockNet

[![CI](https://github.com/chinadongnet/SockNet/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/chinadongnet/SockNet/actions/workflows/ci.yml?query=branch%3Amain)
[![Release](https://img.shields.io/github/v/release/chinadongnet/SockNet?sort=semver)](https://github.com/chinadongnet/SockNet/releases/latest)

一个带图形界面的**多线路网络协议转换应用**。每条线路 = 一个上游（SSH 隧道 / SOCKS5）+ 一个独立的本机 **HTTP 代理**端口 + 一块可选的独立**虚拟网卡**（全局代理）。可整体「全部启动」，也可单条启停；每条线路连上后显示其**公网出口 IP** 并可**测速**。

> Go 网络核心 + Wails v2（Svelte + TypeScript）桌面前端。Windows 优先，架构跨平台。

---

## 功能

- **多线路并行**：配置多个 SSH / SOCKS5 上游，每个映射到不同的本地 HTTP 代理端口；端口、虚拟网卡名/IP 互不冲突（保存时校验）。
- **上游两种**：
  - **SSH 隧道**：提供服务器 IP、账户、以及**密码或私钥（证书）**，通过 SSH 连接直接转发（等价 `ssh -D` 动态转发），服务器无需另装 SOCKS5。可选主机指纹 `SHA256` 校验防中间人。私钥支持 PEM 内容或本地文件路径，可带 passphrase。
  - **SOCKS5**：连接已有 SOCKS5 代理，可选用户名/密码（RFC 1929）。
- **线路组（加速/容灾）**：把多条已配置线路聚合成一条虚拟线路，三种策略——**故障转移**（按优先级顺序，失败自动切换并进入冷却）、**竞速**（每个连接并发拨号、最快者胜出）、**负载均衡**（连接轮转分配）。组本身也有独立代理端口/虚拟网卡。
- **认证账户（凭据复用）**：在「设置 · 认证账户」里统一维护可复用的登录凭据（用户名 + 密码 / 证书），可指定一个**默认账户**。配置线路时下拉选用，同一把 SSH 密钥/密码配置一次即可被多条线路共享；改一处、多线路生效。密钥型账户可不设用户名，由各线路各自填写登录名。
- **本地 HTTP 代理**：HTTPS **CONNECT** 隧道 + 普通 **HTTP** 转发；可选本地代理认证。
- **虚拟网卡 / 全局模式（Windows）**：为线路创建一块 TUN 虚拟网卡（Wintun + gVisor 用户态协议栈），把本机流量路由进去经上游转发，无需给每个程序单独设代理。每条线路有**独立的协议栈与 dialer**，多网卡可同时指向不同上游。路由接管可自动或手动。
- **公网出口 IP 显示 + 测速**（下行 Mbps / 延迟），每线路独立。
- **仪表盘**：配置概览、各线路网络状态与出口 IP，以及**可复制的本机代理地址**（点按钮复制，或选中后 Ctrl+C）。
- **统计**：对运行中线路的流量、连接、实时吞吐做汇总——总量 KPI、各线路流量占比、上游类型分布、线路明细。
- 实时状态 / 流量 / 连接数 / 运行时长 / 日志。
- **配置导出 / 导入**：一键把全部线路导出为 JSON 备份文件，或从文件导入（导入后进入编辑态，核对/补全后再保存生效）。每条线路可加**备注**记录系统、已装服务、备用 IP 等信息。禁用的线路可作为「草稿」保存（无需先填凭据），方便当作服务器通讯录逐步补全。
- **便携配置**：`config.json` 存放在 exe 同级目录，随程序移动。

## 界面

主从式布局：左侧线路列表（状态一览），右侧选中线路的配置与实时状态，日志为可收起的抽屉。常用项直接可见，其余收进「高级设置」。

## 架构

核心引擎是纯 Go、无 UI 依赖、可独立测试。只有 `main.go` 和 `internal/app` 感知 Wails。

```
internal/
  core/            接口契约：Dialer / Upstream / PacketDialer / Connector / Events / State
    httpproxy/     本机 HTTP 代理（CONNECT 隧道 + 转发 + 认证）
    upstream/      SSH / SOCKS5 / Direct / Group（故障转移·竞速·负载均衡）上游实现
    stats/         原子计数 + 活动连接注册表（优雅停用）
    tunstack/      虚拟网卡：Wintun 设备 + gVisor 协议栈 + 路由配置（Windows）
  engine/          单线路生命周期（Engine）+ 多线路管理（Supervisor）
  config/          配置结构 / 校验 / 便携持久化 / v1→v2 迁移 / 凭据封装
  secrets/         系统凭据保管库（Windows 凭据管理器，advapi32 Cred*）
  logging/         有界日志环形缓冲 + 按线路前缀
app/               Wails 绑定层 + 事件适配器（唯一的 Wails 依赖处）
frontend/          Svelte + TypeScript 界面
cmd/mocksocks5/    测试用本地 SOCKS5 服务
```

关键抽象 `core.Upstream` 只是一个具名、可探活的 `Dialer`；HTTP 代理与虚拟网卡的所有出站拨号都走它，因此各类上游（SSH / SOCKS5）与全局模式共用同一条路径。SSH 隧道通过 `direct-tcpip` 通道拨号，对代理层完全透明；会话型上游实现 `Connector`，启动时即建连并校验认证。

## 构建与运行

前置：**Go 1.25+**、**Node 20+**、[Wails CLI](https://wails.io/)、Windows 自带 WebView2。

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.6.0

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
2. 选上游类型（SSH / SOCKS5 / 线路组 / 直连），填服务器地址；SSH 填账户 + 密码或「证书（私钥）」。点「测试上游」验证。**直连**不需要服务器：把本机（可指定某块网卡）的网络出口直接发布为代理，多网卡/多宽带机器可为每块网卡各建一条直连线路，同时输出多个代理。
3. 设本地代理端口（默认 18080，多线路自动递增）。虚拟网卡默认关闭，需要全局代理再开启。
4. 点该线路「启动」或顶部「全部启动」→ 把浏览器/程序的代理指向 `http://127.0.0.1:<端口>`（HTTP）或 `socks5://127.0.0.1:<端口>`（SOCKS5，同一端口自动识别协议）。
5. 连上后查看**公网出口 IP** 并「测速」。

### 虚拟网卡 / 全局模式（Windows）

**前置条件（缺一不可）：**
1. **以管理员身份运行** `SockNet.exe`（创建网卡 + 改路由）。
2. exe 同级目录放 **`wintun.dll`**（amd64）——见 [`third_party/wintun/README.md`](third_party/wintun/README.md)。

- **自动接管路由**（默认）：分配网卡 IP/DNS，加旁路路由排除上游服务器（防回环），再用 `0.0.0.0/1`+`128.0.0.0/1` 把默认路由指向网卡；停止即恢复。
- **手动模式**：只建网卡与协议栈，**不执行任何 netsh / PowerShell / route**，把要执行的命令显示在「路由步骤」里由你手动执行。
- **TCP 全量**代理。**UDP**：SOCKS5 上游经 **UDP ASSOCIATE** 全量转发（QUIC/HTTP3、游戏等可用）；SSH 协议不支持 UDP 转发，仅 DNS 以 DNS-over-TCP 通过，其余 UDP 回退 TCP。**DNS** 一律经上游解析（UDP 中继或 DNS-over-TCP）。

## 配置文件

`config.json` 位于 **exe 同级目录**（便携）。结构为 `{ version, instances[], logLevel, encryptCredentials }`，每个 instance 含 `note / upstream / listen / tun`。**该文件可能含 SSH 私钥/密码，已在 `.gitignore` 中排除，切勿提交或分享。**

顶层还含 `credentials`（认证账户库）与 `defaultCredentialId`；线路的 `upstream.credentialId` 引用某个账户。

**导出 / 导入**：顶栏「导出」把当前配置写成 JSON 文件（含明文凭据，是完整备份，请妥善保管）；「导入」从 JSON 文件读入并载入编辑态，核对后点「保存」生效。格式示例见 [`examples/config.example.json`](examples/config.example.json)（含 SSH / SOCKS5 / 线路组，及一个被引用的认证账户）。

## 测试脚本

`test-proxies.ps1`（置于 exe 同级目录）读取 `config.json`，逐条通过本地 HTTP 代理测试出口公网 IP 与延迟：

```powershell
.\test-proxies.ps1          # 出口 IP + 延迟
.\test-proxies.ps1 -Speed   # 额外测下行 Mbps
```

## 安全说明

- 默认配置（含密码/私钥）以明文 JSON 存于 exe 目录，与 clash/v2ray 等同类工具一致；请妥善保管，勿提交到版本库（已默认忽略）。
- **凭据加密存储**（左侧栏开关）：开启后密码/私钥/passphrase 写入 **Windows 凭据管理器**（当前用户 DPAPI 加密），`config.json` 中仅保留 `@wincred` 占位符；大私钥自动分块存储。注意开启后配置不再可整体便携迁移（凭据跟随 Windows 用户）。
- 本地代理默认仅监听 `127.0.0.1`；可在线路的「监听地址」中改为局域网（`0.0.0.0`）或指定网卡 IP，对外开放时建议开启本地代理认证。
- **详情统计默认关闭**：开启后按连接记录访问的域名/URL 等敏感浏览元数据。记录只存内存（上限 1000 条），不写入磁盘，退出即清空，可随时在统计页「清空」。
- 需注意：**日志面板独立于该开关**，代理运行时始终会把目标主机写入内存日志环（上限 1000 条）用于排障；完整 URL 的**路径与查询参数**仅在开启详情统计时才写入日志。两者都不落盘，用日志面板的「清空」可一并清除后端留存。
- SSH 主机指纹默认不校验（会告警）；填入 `SHA256:` 指纹可防中间人。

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

## 更新日志

见 [CHANGELOG.md](CHANGELOG.md)；各版本安装包见 [Releases](https://github.com/chinadongnet/SockNet/releases)。

## 许可

[MIT](LICENSE)
