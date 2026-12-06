# jbox

基于对 `jbox-v0.1.503` 架构与接口契约的梳理，从零编写的**开源可修改 Go 面板后端**。

## 目录结构

- `cmd/jbox-panel/main.go`：入口（支持 `serve` 子命令与 `PORT`/`HOST`/`JBOX_ROOT`/`ZASHBOARD_DB_PATH`/`JBOX_PLATFORM` 环境变量）
- `internal/auth/`：面板密码初始化、登录、修改密码与 HMAC Session Cookie 鉴权（`/api/auth/*`）
- `internal/storage/`：基于 `modernc.org/sqlite` 的纯 Go SQLite 持久化（无 CGO，支持跨平台静态编译）
- `internal/assets/`：托管 `panel/dist`（支持 `.gz` 预压缩资源与 SPA fallback）
- `internal/configapi/`：`/api/storage`、订阅拉取与解析（Clash YAML / sing-box JSON / Base64 分享链接）、分组、Profile 配置
- `internal/engine/`：配置生成引擎（同时生成 `sing-box.json` 与 `mihomo.yaml`）
- `internal/kernel/`：内核部署、启停（Linux 下自动调用 `jbox-ctl` 或 `/etc/init.d/jbox`，macOS 下以开发模式运行）
- `internal/proxy/`：`/api/controller` 与 `/api/controller-ws/*` 反向代理到内核 Clash API
- `internal/probe/`：节点 TCP 延迟探测、质量评分与故障转移状态
- `internal/dnsdiag/`：DNS 过滤记录查询与上游 DNS 测试
- `internal/mosdns/`：内置 MosDNS（v5.3.3，53 端口）服务纳管、防回环配置生成、原子规则自动更新、Prometheus 指标与实时解析/拦截日志
- `internal/contentfilter/`：内容过滤规则 CRUD

## 编译与运行

### 1. 本地编译（macOS 开发调试）
```bash
go build -o bin/jbox-panel ./cmd/jbox-panel
sh scripts/copy-assets.sh
JBOX_ROOT=$PWD/runtime PORT=3036 ./bin/jbox-panel serve
```

### 2. 交叉编译为 Linux x86-64（部署到 Debian/Ubuntu/OpenWrt）
```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o jbox-panel-linux-amd64 ./cmd/jbox-panel
```
将编译出的二进制替换 `/opt/jbox/bin/jbox-panel` 即可无缝配合 `jbox-panel.service` 与 `jbox-ctl` 运行。
