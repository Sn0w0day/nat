# natunnel

轻量级内网穿透（反向隧道）系统，类似 frp。内网机器上的客户端主动连接服务端，服务端通过管理后台配置「公网出口端口 / 域名 → 客户端 → 客户端内目标地址」的映射：

```
访问者 ──TCP──▶ 服务端公网监听（端口或域名）
                    │  yamux 多路复用开流
                    ▼
              控制连接（TCP，可选 TLS）
                    ▲  客户端拨号内网目标并双向转发
外部用户 ◀────────────────────────▶ 内网服务（如 127.0.0.1:8080）
```

## 特性

- **单文件二进制**：服务端与客户端均为 Go 编写（`CGO_ENABLED=0`），Linux 静态链接，无运行时依赖
- **内嵌管理后台**：侧边栏式中文界面，随服务端二进制分发，无 CDN、无数据库
- **多客户端**：每个客户端独立 ID + Token，规则可指定转发到任意客户端
- **动态规则**：创建即监听、改端口自动重绑、删除即释放，无需重启
- **域名绑定 + 自动 HTTPS**：规则可绑定域名，自动写 nginx 站点并通过 certbot 签发 Let's Encrypt 证书
- **访问密钥**：规则可设置密钥，nginx 层校验 `Authorization: Bearer` 或 `?token=`，防止公网裸调
- **系统监控**：仪表盘展示服务器信息、内存/磁盘占用、本机全部监听端口
- **低占用高性能**：yamux 多路复用 + 32KB 缓冲池 + 原子计数，空载内存约 10MB，实测 2000 并发请求零错误
- **稳定**：客户端断线指数退避重连、panic 隔离、优雅退出、规则原子持久化

## 安装

### 下载预编译二进制

从 [Releases](../../releases) 下载对应平台文件：

| 平台 | 服务端 | 客户端 |
| --- | --- | --- |
| Linux x86_64 | `natunnel-server-linux-amd64` | `natunnel-client-linux-amd64` |
| Linux arm64 | `natunnel-server-linux-arm64` | `natunnel-client-linux-arm64` |
| macOS Apple 芯片 | `natunnel-server-darwin-arm64` | `natunnel-client-darwin-arm64` |
| macOS Intel | `natunnel-server-darwin-amd64` | `natunnel-client-darwin-amd64` |

```bash
chmod +x natunnel-server natunnel-client
```

### 从源码编译

需要 Go 1.22+：

```bash
make build    # 本机二进制 → dist/
make cross    # 交叉编译 darwin/linux × amd64/arm64，共 8 个二进制 → dist/
```

## 快速开始

### 1. 启动服务端

```bash
cp examples/server.yaml server.yaml
```

编辑 `server.yaml`，至少修改：

```yaml
auth:
  admin_password: "改成你自己的强密码"     # 后台登录密码
clients:
  - id: "my-client"                       # 首次启动的初始客户端（之后可在后台增删改）
    name: "我的电脑"
    token: "至少16字节的随机字符串"
```

启动：

```bash
./natunnel-server -config server.yaml
```

看到以下日志即成功：

```
level=INFO msg="admin dashboard started" addr=127.0.0.1:7500 url=http://127.0.0.1:7500/
level=INFO msg="control listener started" addr=0.0.0.0:7000
```

### 2. 启动客户端（内网机器）

在管理后台「客户端」页点击「接入」，会显示完整的接入命令（下载、配置、启动），复制执行即可。或手动创建 `client.yaml`：

```yaml
server_addr: "你的服务端IP:7000"
client_id: "my-client"
token: "与服务端一致的token"
```

启动：

```bash
./natunnel-client -config client.yaml
```

### 3. 配置端口映射

浏览器打开 `http://服务端IP:7500/`，使用管理密码登录：

1. 在「端口映射」页点击「新建规则」
2. 填写：
   - **出口端口**：服务端对外监听的端口，如 `8080`
   - **客户端**：选择已接入的客户端
   - **目标地址**：客户端内网的服务地址，如 `127.0.0.1:80`
3. 保存后立即生效

现在访问 `http://服务端IP:8080` 即可到达内网机器的 `127.0.0.1:80`。

## 服务端配置（server.yaml）

```yaml
server:
  control_addr: "0.0.0.0:7000"     # 客户端接入端口
  admin_addr: "127.0.0.1:7500"      # 管理后台监听地址
  public_bind_addr: "0.0.0.0"       # 规则出口端口的监听网卡
  client_endpoint: ""               # 客户端接入地址（后台「接入指引」展示用），如 "203.0.113.5:7000"
  data_file: "./data.json"          # 规则/客户端/密码持久化文件
  log_level: "info"                 # debug|info|warn|error
  shutdown_timeout: 10s             # 优雅退出超时
  drain_timeout: 0s                 # >0 时停用/删除规则会等待活动连接结束

tls:                                # 可选：控制连接 TLS 加密
  enabled: false
  cert_file: ""
  key_file: ""

auth:
  admin_password: "change-me"         # 后台密码，与 admin_password_bcrypt 二选一
  admin_password_bcrypt: ""          # bcrypt 哈希，可用 natunnel-server -hash-password 生成
  session_ttl: 24h                   # 登录会话有效期
  session_secret: ""                 # 留空则每次启动随机生成（重启后需重新登录）
  cookie_secure: false               # 经 HTTPS 反向代理访问后台时建议开启
  trust_proxy: false                 # 经反向代理时置 true，从 X-Forwarded-For 取真实 IP
  login_rate_limit: 5                # 每分钟每 IP 登录尝试次数，0 关闭

clients:                             # 首次启动导入的初始客户端（之后以后台为准）
  - id: "my-client"
    name: "我的电脑"
    token: "至少16字节"

mux:                                 # yamux 多路复用参数
  accept_backlog: 256
  keepalive_interval: 30s
  connection_write_timeout: 10s
  max_stream_window: 524288          # 每流接收窗口，512KB；高 RTT 链路可调 1MB
  stream_open_timeout: 15s
  stream_close_timeout: 5m

limits:
  handshake_timeout: 10s
  auth_rate_limit: 10                # 每分钟每 IP 认证失败上限（防暴力），0 关闭
  max_rules: 200

nginx:                               # 可选：域名绑定 + 自动签发 Let's Encrypt 证书
  enabled: false
  sites_dir: "/etc/nginx/sites-available"
  enabled_dir: "/etc/nginx/sites-enabled"
  webroot: "/var/www/html"           # certbot HTTP-01 校验目录
  certs_dir: "/etc/letsencrypt/live"
  certbot_bin: "certbot"
  certbot_email: ""                  # 留空使用 --register-unsafely-without-email
  reload_cmd: "systemctl reload nginx"
```

### 配置项说明

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `server.control_addr` | `0.0.0.0:7000` | 客户端接入端口 |
| `server.admin_addr` | `127.0.0.1:7500` | 管理后台监听地址 |
| `server.public_bind_addr` | `0.0.0.0` | 规则出口端口的监听网卡 |
| `server.client_endpoint` | 同 `control_addr` | 后台「接入指引」中展示的客户端连接地址 |
| `server.data_file` | `./data.json` | 数据文件（规则、客户端、修改后的密码） |
| `auth.admin_password` | — | 后台登录密码（明文，二选一） |
| `auth.admin_password_bcrypt` | — | 后台密码 bcrypt 哈希（二选一，更安全） |
| `auth.session_secret` | 随机 | Cookie 签名密钥；固定后可跨重启保持登录 |
| `auth.cookie_secure` | `false` | HTTPS 部署时置 true |
| `auth.trust_proxy` | `false` | 反向代理后取真实客户端 IP 用于限速 |
| `limits.auth_rate_limit` | `10` | 控制端口每分钟每 IP 认证失败上限 |
| `nginx.enabled` | `false` | 启用后规则可绑定域名并自动签发 HTTPS 证书 |

生成 bcrypt 密码哈希：

```bash
./natunnel-server -hash-password
# 输入密码后输出 $2a$10$...，填入 auth.admin_password_bcrypt
```

## 客户端配置（client.yaml）

```yaml
server_addr: "服务端IP:7000"
client_id: "my-client"
token: "与服务端一致"
log_level: "info"

tls:                                 # 服务端开启 TLS 时同步开启
  enabled: false
  insecure_skip_verify: false         # 自签证书且未配置 ca_file 时可临时开启
  ca_file: ""                         # CA 证书路径
  server_name: ""                     # 证书为 DNS SAN 且按 IP 连接时填写

reconnect:                            # 断线重连（指数退避 + 抖动）
  min_interval: 1s
  max_interval: 30s
  jitter: 0.2
  stable_after: 30s                  # 连接稳定超过该时长后重置退避

dial:
  timeout: 5s                         # 拨号内网目标超时
  keepalive: 30s

mux: { ...同服务端... }

limits:
  handshake_timeout: 10s
  max_streams: 512                    # 并发流上限，0 不限制

allowed_targets: []                   # 非空时仅允许拨号这些精确目标（纵深防御）
# allowed_targets:
#   - "127.0.0.1:80"
```

## 管理后台

默认监听 `127.0.0.1:7500`，浏览器访问 `http://127.0.0.1:7500/`。

### 仪表盘

- 统计卡：在线客户端、监听规则、活动连接、累计流量
- 服务器信息：主机名、系统、内核、CPU、运行时长、端口配置、数据文件
- 系统资源：内存与磁盘使用率（含本进程内存）
- 端口占用：本机全部 TCP 监听端口及所属进程（Linux）

### 客户端管理

- **新增**：ID 与 Token 可留空自动生成
- **接入指引**：每行「接入」按钮展示下载、配置、启动三段命令，可一键复制
- **编辑**：修改名称 / Token
- **删除**：有关联规则时需先删除规则

### 端口映射

- 新建/编辑规则：名称、客户端、出口端口、目标地址、绑定域名（可选）、访问密钥（可选）
- 实时显示：规则状态、证书状态、活动/累计连接数、入/出流量
- 证书签发失败时显示「重试」按钮

### 设置

- 在线修改管理密码（写入 data.json，优先于配置文件，重启后仍生效）

## 域名绑定与自动 HTTPS

为规则绑定域名后，服务端自动：

1. 生成 nginx 站点（80 端口 ACME 校验 + 跳转 HTTPS，443 端口 TLS 反代到规则端口）
2. 调用 certbot 签发 Let's Encrypt 证书（HTTP-01 验证）
3. 重载 nginx

前提条件：

- 服务器已安装 `nginx` 与 `certbot`
- 域名已解析到服务器（A 记录）
- `server.yaml` 中 `nginx.enabled: true`

绑定域名后：

- 通过 `https://域名` 访问，证书自动续期（certbot.timer）
- 该规则的出口端口只监听 `127.0.0.1`，不再对外暴露
- 修改域名或访问密钥时自动重建站点配置

## 访问密钥

为规则设置访问密钥后，请求必须携带以下任一凭证，否则返回 401：

```bash
# 方式一：Authorization 头（OpenAI SDK 等客户端通用）
curl https://app.example.com/v1/models \
  -H "Authorization: Bearer <密钥>"

# 方式二：查询参数（浏览器可直接访问）
https://app.example.com/v1/models?token=<密钥>
```

- 密钥至少 16 个字符，可在后台一键随机生成
- 每条规则独立，互不影响
- 留空则不校验

## 部署

### systemd（服务端）

```ini
[Unit]
Description=natunnel server
After=network.target

[Service]
ExecStart=/opt/natunnel/natunnel-server -config /opt/natunnel/server.yaml
Restart=on-failure
RestartSec=2
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now natunnel
```

### systemd（客户端）

```ini
[Unit]
Description=natunnel client
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=nobody
ExecStart=/opt/natunnel/natunnel-client -config /opt/natunnel/client.yaml
Restart=always
RestartSec=2
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
```

### 管理后台放到 HTTPS 反向代理后

```nginx
server {
    listen 443 ssl;
    server_name admin.example.com;

    ssl_certificate     /path/fullchain.pem;
    ssl_certificate_key /path/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:7500;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

对应配置：`auth.cookie_secure: true`、`auth.trust_proxy: true`。

## 工作原理

### 线路协议

- 帧格式：`uint16 大端长度 + JSON`（认证握手与每个流的首帧），之后为原始字节
- 认证：客户端连接控制端口后发送 `auth` 帧（client_id + token），服务端常量时间比对
- 流头：服务端为每个访问者连接开一个 yamux 流，首帧携带目标地址等信息

### 半关闭语义

一个方向 EOF 后仅关闭写端（TCP `CloseWrite` / yamux FIN），HTTP keep-alive、WebSocket 等协议正常工作。

### 连接生命周期

- 客户端断线后指数退避重连（1s→30s，±20% 抖动）
- 服务端重启后从 `data.json` 恢复规则并重新监听
- 重复 client_id 接入时替换旧会话
- 所有连接级 goroutine 有 panic 恢复，互不影响

## 常见问题

**Q：出口端口被占用？**
后台创建规则时会提示「端口已被规则占用」或绑定失败。仪表盘「端口占用」可查看服务器所有监听端口。

**Q：客户端显示离线？**
检查客户端进程是否运行、`server_addr` 是否可达、`client_id`/`token` 是否与服务端一致。客户端日志会打印认证失败原因。

**Q：修改了 server.yaml 里的 clients 不生效？**
客户端列表首次启动后以 `data.json` 为准，请直接在后台「客户端」页管理。

**Q：忘记管理密码？**
编辑 `server.yaml` 修改 `auth.admin_password`，并删除 `data.json` 中 `settings.admin_password_hash` 字段后重启。

**Q：统计数字重启后清零？**
连接数、流量统计为内存数据，重启服务端后清零，属预期行为。

**Q：macOS 上 7000 端口被占用？**
macOS 的 AirPlay 接收器默认占用 7000 端口，可改用其他端口（如 17000）。

**Q：如何加密隧道链路？**
两端配置 `tls.enabled: true`，服务端提供证书，客户端配置 CA 或 `insecure_skip_verify`。

## 开发

```bash
go test ./...        # 单元测试 + 端到端集成测试
go test -race ./...  # 竞态检测
go vet ./...         # 静态检查
gofmt -l .           # 格式检查
```

项目结构：

```
cmd/server        服务端入口
cmd/client        客户端入口
internal/config   配置解析与校验
internal/protocol 线路协议（长度前缀 JSON 帧）
internal/pipe     半关闭感知的双向转发 + 缓冲池 + 字节计数
internal/muxutil  yamux 配置
internal/tlsutil  TLS 配置
internal/safego   goroutine panic 恢复
internal/server   服务端：控制面、会话注册表、规则管理、客户端管理、
                  系统监控、nginx 集成、JSON 存储、管理 API、内嵌 UI
internal/client   客户端：重连循环、流处理
internal/e2e      全链路集成测试
```

## 说明与限制

- 规则为纯 TCP 转发（含 HTTPS/WebSocket 端到端），不支持 UDP
- 绑定域名的规则出口端口仅本机监听；未绑定的规则按出口端口对外监听
- 端口 <1024 需要 root 或 `CAP_NET_BIND_SERVICE`
- 管理后台默认只监听 `127.0.0.1`，对外暴露时请置于 HTTPS 反向代理后

## License

MIT
