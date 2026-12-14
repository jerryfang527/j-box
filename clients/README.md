# J-Box 跨平台客户端（首期 Windows，支持 Sing-Box / Mihomo 双内核）

J-Box 客户端参照 Open-Box 的「路由器端统一管理 + 客户端配对同步 + 本地内核分流」架构设计，同时在桌面端保留了 **Sing-Box / Mihomo 双内核自由切换** 能力，并按三层模块化分层，为后续平滑扩展 **macOS / Linux / Android** 做好底座。

---

## 一、三层架构总览

```text
clients/
├── core/                  # 【全平台共享纯 Go 核心（零 CGO）】
│   ├── store/             # 多服务器档案、偏好设置原子落盘持久化
│   ├── syncclient/        # J-Box 服务端配对（4 位配对码 / jbox://pair?...）与配置同步
│   ├── configgen/         # 复用 J-Box engine，生成 Sing-Box JSON & Mihomo YAML（支持系统代理 / TUN）
│   ├── clashapi/          # 统一 Clash REST API 客户端（代理组、测速、切换、连接、实时速率）
│   └── runtime/           # 双内核子进程生命周期托管、平滑切换与 500 行环形日志缓冲
├── daemon/                # 【系统集成与后台总控】
│   ├── platform/          # Windows 系统代理（注册表 + wininet.dll 立即生效）、Wi-Fi SSID 检测、开机自启
│   ├── controller/        # 客户端总控状态机（连接/断开、双内核/双模式切换、Wi-Fi 自动暂停与恢复）
│   ├── ipc/               # 本地鉴权 HTTP IPC 服务（127.0.0.1:17778）
│   └── cmd/jbox-daemon/   # 独立后台守护进程（供 Windows 服务模式零 UAC 运行 TUN）
└── desktop/               # 【跨平台桌面端（Windows / macOS / Linux 共用）】
    ├── frontend/          # Vue 3 + TypeScript + Vite 轻量前端（4 大页面，gzip 仅 ~43 KB）
    ├── webapi/            # 本地 REST JSON API 与 SPA 托管
    ├── assets.go          # //go:embed 内嵌编译后的前端产物
    └── cmd/jbox-desktop/  # 单文件桌面入口（Windows 自动以 Edge --app 独立窗口打开，退出自动还原系统代理）
```

> **多端扩展路径**：
> - **macOS / Linux**：只需在 `clients/daemon/platform/` 补充对应平台的系统代理与 Wi-Fi hook，即可直接编译 `clients/desktop`。
> - **Android**：`clients/core/` 为纯 Go 无 CGO，后续可通过 `gomobile bind` 编译为 `.aar` 供 Android 客户端复用全部配对、同步与配置生成逻辑。

---

## 二、Windows 客户端快速上手

### 1. 准备双内核（便携版）
- 通过 GitHub Actions（`.github/workflows/build-windows-client.yml`）产出的便携包**已自动内置 `bin/sing-box.exe` 与 `bin/mihomo.exe`**，解压即用。
- 若在本地通过 `scripts/build-windows-client.sh` 交叉编译，将 `sing-box.exe` 和/或 `mihomo.exe` 放入与 `jbox-desktop.exe` 同级的 `bin/` 目录即可。

### 2. 配对你的 J-Box 服务器
1. 在 J-Box 面板调用或查看「客户端配置」（`GET /api/jbox/client-config`），获取 **4 位配对码**（如 `4829`）与服务器地址（如 `http://172.16.17.247:7777` 或 `jbox://pair?host=172.16.17.247&port=7777&routerId=...`）。
2. 双击运行 `jbox-desktop.exe`，进入左侧 **「设置」→「添加 / 配对服务器」**，填写服务器地址与 4 位配对码，点击 **「立即配对并同步」**。
3. 之后路由器端修改订阅、分流或节点组时，在客户端断开连接后点击 **「同步配置」** 即可一键跟上。

### 3. 双内核与代理模式切换
- **双内核切换**：首页分段控件直接切换 `Sing-Box` / `Mihomo`，已连接时会自动重新生成对应内核配置并平滑重启生效。
- **代理模式切换**：
  - **系统代理（默认）**：免提权、开箱即用，退出客户端或按 `Ctrl+C` 自动还原 Windows 系统代理。
  - **TUN 透明代理**：接管全局流量（建议以管理员身份或配合 `jbox-daemon.exe` 后台服务运行）。
- **指定 Wi-Fi 自动暂停**：在「设置」中填入家里 Wi-Fi 名称（例如回家后由 `172.16.17.247` 旁路由透明代理），客户端连上该 Wi-Fi 时自动暂停本地 VPN，离开后自动恢复连接。

---

## 三、本地开发与交叉编译

```bash
# 1. 运行全套 Go 并发与单元测试（含服务端同步协议 + 客户端核心 + 守护总控 + 桌面 API）
go test -race ./internal/... ./clients/...

# 2. 在 macOS / Linux 上一键打包 Windows 64 位便携版 zip
sh scripts/build-windows-client.sh v0.1.0
```
