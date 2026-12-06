<div align="center">

# J-Box

**一体化开源透明代理与 DNS 中心（Go 后端 + Sing-Box / Mihomo 双内核 + 内置 MosDNS）**

[![Release](https://img.shields.io/github/v/release/jerryfang527/j-box?style=flat-square&color=10b981)](https://github.com/jerryfang527/j-box/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.24+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![Platform](https://img.shields.io/badge/Linux-Debian%20%7C%20Ubuntu%20x86__64-blue?style=flat-square)](https://github.com/jerryfang527/j-box/releases)

</div>

---

**J-Box** 是一套面向软路由与 Linux 旁路由（Debian / Ubuntu x86_64）的一体化透明代理管理方案。后端采用纯 Go（无 CGO，SQLite 纯 Go 驱动）从零编写，内置 **Sing-Box / Mihomo** 双代理内核与 **MosDNS v5.3.4** DNS 中心，所有订阅、分流、AI 节点筛选、DNS 与系统维护均可在 Web 面板一站式完成，无需手写配置文件。

---

## 核心特性

- **双内核自由切换（Sing-Box / Mihomo）**
  - 一键生成并部署 `config.json`（Sing-Box）与 `mihomo.yaml`（Mihomo），支持 TUN 透明代理、域名嗅探（默认开启）、屏蔽 QUIC（UDP 443）、进内核前直连放行（`nftables`）。
  - GeoSite / GeoIP 规则集与国内直连 IP 段均内置 **7 天自动更新**，开箱即用。
- **内置 MosDNS 一体化 DNS 中心（v2.0+）**
  - 集成 MosDNS v5.3.4（53 端口）并由 `systemd` 统一纳管，自动防回环分流、原子更新规则、提供 Prometheus 指标与实时解析/拦截日志。
- **Gemini & Antigravity 节点自动筛选器**
  - 在双内核中内置 **16 个隔离本机探测通道**（`127.0.0.1:17890 ~ 17905`），不干扰正常流量。
  - 每个节点通过独立新建代理隧道并发校验：**真实出口国家**（自动剔除 `CN/HK/MO/RU` 等不支持地区）+ `gemini.google.com/app` + `antigravity.google` + `daily-cloudcode-pa.googleapis.com`。
  - 自动按真实出口地区生成 `AI-美国`、`AI-日本`、`AI-新加坡` 等 `urltest` 节点组，并聚合到 `Gemini & Antigravity` 策略组；支持 **按真实出口重命名节点**（保留原名防重名）、订阅更新自动触发、定时重筛与筛完自动重启生效。
- **可视化分流、测速与全量迁移**
  - 完整支持 Clash YAML / sing-box JSON / Base64 分享链接订阅解析、节点延迟与质量评分、目标分流与可自定义的 **`兜底-自动`** 系统兜底策略。
  - 面板内置 **在线检查更新 / 一键升级 / 定时自动更新**（自动识别直连与 `ghfast.top` / `gh-proxy.com` 国内镜像，支持低速自动切换与 HTML 更新日志解析）。
  - 支持 **全量配置导出与导入**（含分流、节点组、订阅与节点、规则集、MosDNS 与 AI 筛选器设置，自动排除面板密码），新设备导入即用。

---

## 快速安装

> **环境要求**：Debian 12 / 13 或 Ubuntu 22.04+（`x86_64` / `amd64`，支持 `systemd`），建议内存 ≥ 256 MB、可用磁盘 ≥ 256 MB，使用 `root` 权限执行。

### 1. 一键安装（直连 GitHub）

```bash
curl -fsSL https://raw.githubusercontent.com/jerryfang527/j-box/main/install.sh | sh
```

### 2. 国内镜像加速安装（推荐国内网络环境）

```bash
curl -fsSL https://ghfast.top/https://raw.githubusercontent.com/jerryfang527/j-box/main/install.sh | sh
```

### 3. 指定面板端口安装（默认 `7777`）

```bash
curl -fsSL https://raw.githubusercontent.com/jerryfang527/j-box/main/install.sh | sh -s -- --port 3080
```

安装完成后，浏览器访问 `http://<设备IP>:7777` 即可设置初始管理密码并进入面板。

---

## 命令行管理与卸载

安装后会在系统注册 `/usr/local/bin/jbox` 管理命令，SSH 登录后直接输入 `jbox` 即可打开交互菜单：

```bash
jbox
```

| 选项 / 子命令 | 说明 |
| :--- | :--- |
| `1` / `jbox status` / `jbox password` | 查看面板地址、当前端口、登录密码与服务状态（面板 / 内核 / MosDNS） |
| `2` / `jbox restart` | 启动 / 重启面板与内核服务 |
| `3` / `jbox stop` | 停止服务（紧急恢复网络直连） |
| `4` / `jbox port <端口>` | 修改面板监听端口并自动重启 |
| `5` / `jbox update` | 在线拉取最新版本升级（自动探测镜像） |
| `6` / `jbox uninstall` | 彻底卸载 J-Box、恢复 `systemd-resolved` 并清理 `nftables` 表与 `/opt/jbox` |

也可以直接运行仓库中的一键卸载脚本：

```bash
curl -fsSL https://raw.githubusercontent.com/jerryfang527/j-box/main/uninstall.sh | sh
```

---

## 仓库目录结构

```text
.
├── cmd/jbox-panel/          # 面板服务入口（serve / password 子命令）
├── internal/
│   ├── assets/              # 静态前端资源托管（支持 .gz 预压缩与 SPA fallback）
│   ├── auth/                # 面板密码初始化、登录鉴权与 HMAC Session Cookie
│   ├── collector/           # 系统资源、流量统计、全量备份导入导出、在线自更新器
│   ├── configapi/           # Profile、订阅拉取与解析、节点重命名、分组与规则集 API
│   ├── contentfilter/       # 内容过滤规则存储与 CRUD
│   ├── dnsdiag/             # DNS 上游测试与解析日志查询
│   ├── engine/              # Sing-Box (config.json) & Mihomo (mihomo.yaml) 配置生成引擎
│   ├── kernel/              # 内核启停、切换预检、服务状态管理
│   ├── mosdns/              # 内置 MosDNS v5.3.4 纳管、防回环配置、规则更新与指标
│   ├── probe/               # 节点测速、质量评分、站点测速、Gemini & Antigravity 16 通道筛选器
│   ├── proxy/               # Clash API (/api/controller & WebSocket) 反向代理
│   ├── server/              # HTTP 路由组装、兼容层与集成测试
│   └── storage/             # 基于 modernc.org/sqlite 的纯 Go SQLite 持久化层
├── runtime/
│   ├── debian/              # Debian/Ubuntu systemd 服务单元、jbox CLI 与控制脚本
│   ├── openwrt/             # OpenWrt 内核启动脚本与兼容文件
│   └── panel/dist/          # Web 前端静态资源（含 J-Box 品牌资源与 AI 筛选器 / MosDNS 扩展 UI）
├── scripts/
│   ├── build-release.sh     # 测试、交叉编译 linux/amd64 并打包发布 tar.gz
│   ├── deploy-linux.sh      # 开发调试用一键推送二进制到目标 Linux 主机
│   └── install.sh           # 一键安装脚本副本（与根目录 install.sh 同步）
├── install.sh               # 一键安装脚本（Debian / Ubuntu x86_64）
└── uninstall.sh             # 一键卸载脚本
```

---

## 本地开发与构建

### 1. 运行测试与本地调试（macOS / Linux）

```bash
go test ./...
go build -o bin/jbox-panel ./cmd/jbox-panel
JBOX_ROOT=$PWD/runtime PORT=7777 ./bin/jbox-panel serve
```

### 2. 交叉编译并打包 Release

```bash
sh scripts/build-release.sh v2.0.4
```

产物输出在 `dist/jbox-v2.0.4-linux-amd64.tar.gz`，同时 `bin/jbox-panel-linux-amd64` 可通过 `sh scripts/deploy-linux.sh <目标IP>` 快速部署到测试机。

### 3. 版本号规范（语义化版本 `a.b.c`）

- **`c`（Patch）**：Bug 修复与体验微调（如 `v2.0.1` → `v2.0.2`）
- **`b`（Minor）**：新增小功能或独立模块增强（如 `v2.0.x` → `v2.1.0`）
- **`a`（Major）**：重大架构升级或核心大功能（如 `v1.x.x` → `v2.0.0`）

---

## 致谢与说明

- 本项目前端交互架构与代理生态参考自 [Open-Box](https://github.com/liandu2024/Open-Box)、[sing-box](https://github.com/SagerNet/sing-box)、[mihomo](https://github.com/MetaCubeX/mihomo) 与 [mosdns](https://github.com/IrineSistiana/mosdns)。
- 本项目仅供网络学习、研究与合法合规的自建网络管理使用，请遵守当地法律法规。
