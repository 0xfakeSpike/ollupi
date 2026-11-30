# 把 ollupi 跑成一个服务器

`ollupi serve` 在一台机器上跑一个完整的 ollupi 部署：网关和会话调度。命令与文件操作交给配置好的外部沙箱提供者。桌面端把它的地址和 token 注册成一个服务器，就能连过去；一个服务器可以被多台桌面端使用。

Desktop 的「在这台 Mac 上开始」会启动独立的 Ollupi 和 Mac Sandbox 进程。连接远程部署时，Desktop 直接用服务器地址和 token。桌面端的内置浏览器是它作为设备声明的工具（见下面「设备的工具」），连哪台服务器都能用。

## 启动

独立启动需要配置至少一个沙箱。下面以 Cloudflare bridge 为例，部署在内网的 Mac runner 使用 `OLLUPI_MAC_SANDBOX_URL` 和 `OLLUPI_MAC_SANDBOX_TOKEN`。如果要在 Mac runner 中使用 GitHub 工作区，在 runner 配置中设置 `"manageWorkspaces": true`，并给 Ollupi 设置 `OLLUPI_MAC_SANDBOX_MODE=workspace`。

```bash
go install -tags sqlite_fts5 github.com/0xfakeSpike/ollupi/cmd/ollupi@latest

export OLLUPI_GATEWAY_TOKEN=$(openssl rand -hex 32)
export OLLUPI_OPERATOR_TOKEN=$(openssl rand -hex 32)
export SANDBOX_API_URL='https://<bridge>'
export SANDBOX_API_KEY='<bridge-token>'
ollupi serve --home ~/.ollupi --listen 127.0.0.1:7777 --allow-origin ollupi
```

启动后打印：

```
ollupi serve
  address   ws://127.0.0.1:7777/
  profiles  admin
  tokens    a gateway token, a dot and a profile, e.g. <secret>.admin
```

token 不打印：它就是启动时给的 `OLLUPI_GATEWAY_TOKEN` 或 `OLLUPI_OPERATOR_TOKEN`。一个连接的 token 是「密钥.身份」：点前面是密钥，点后面是库里已有的身份；密钥里不能有点。

- 网关 token：以普通用户身份连接。能用模型、会话、工作区，不能改所有身份共用的模型目录，也不能新建身份。
- 运营者 token：同时是运营者，可以改模型、新建和命名身份。只给完全信任的桌面端。

服务器第一次启动、库里还没有身份时，会初始化一个 `admin` 身份（显示名 Admin）。用运营者 token 连 `<operator-token>.admin` 就是管理员。注意管理员权限来自运营者 token，不是这个身份：同一个 `admin` 用普通 token 连，就只是普通用户。之后别的身份由运营者在桌面端的「设置 → 身份」里新建，id 是新的 uuid；token 只认库里已有的身份。

## 参数

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--home` | `$OLLUPI_HOME` 或 `~/.ollupi` | 数据库、附件、每个身份的文件夹 |
| `--listen` | `127.0.0.1:7777` | 网关监听的地址。默认只监听本机；要直接对外就换成 `0.0.0.0:7777` 或具体的网卡地址，并用 `--allow-host` 放行访问它的 Host |
| `--allow-host` | 空 | 除 `localhost`、`127.0.0.1`、`::1` 之外，还接受哪些 Host 名（不带端口），逗号分隔；反向代理不改写 Host 时用 |
| `--allow-origin` | 空 | 除本机之外，还接受哪些 WebSocket Origin，逗号分隔。桌面端的页面 Origin 是 `app://ollupi`，所以填 `ollupi` |
| `--tls-cert` / `--tls-key` | 空 | PEM 证书和私钥；两个都给时直接服务 `wss://`，否则是 `ws://` |
| `--gateway-token` / `--operator-token` | 读同名环境变量 | 也可以从参数给；优先用环境变量，命令行参数在进程列表里能被别的用户看到 |
| `--scratch scratch` | 空 | 仅在连接 Desktop 的回环 runner 并恢复既有本机环境时使用。沿用第一个身份已有的 `home/scratch` 文件夹 |
| `--starter-skills` | 空 | 一个文件夹，里面每个子文件夹是一个技能（SKILL.md 和旁边的文件）；每个新身份的主 agent 都从这些技能开始。仓库的 `examples/skills` 是一个例子 |
| `--cloudflare-sandbox` / `--cloudflare-root` | `data/cloudflare-sandbox.json` / `/workspace` | Cloudflare bridge 地址和工作目录。可用 `--cloudflare-sandbox` 或 `SANDBOX_API_URL` 覆盖保存的地址，同时设置 `SANDBOX_API_KEY` |
| `--default-sandbox` | 自动选择唯一提供者 | 同时配置多个提供者时指定新身份默认使用的提供者，例如 `mac` 或 `cloudflare` |

## 在本机常驻：launchd

在 Mac 上让 `ollupi serve` 开机就跑、崩了自动重启，用 launchd。[`examples/launchd`](../examples/launchd) 里有一份 plist 和步骤：token 写在 plist 的 `EnvironmentVariables` 里（文件权限设成 600），日志写到 `~/Library/Logs/ollupi`。桌面端的服务器列表里加一项 `ws://127.0.0.1:7777`，token 填 `<operator-token>.<身份>`。

## 设备的工具

一个连接可以在 `initialize` 里说自己来自用户的哪台设备（`device`），并声明这台设备能执行的工具（`tools`），比如桌面端的内置浏览器。这些工具在设备连着时加进这个用户的工具里，从下一次 run 起 agent 就能用；权限判定和审批与别的工具一样。

调用不经同步 RPC：引擎在对话日志里记一条「等设备」的条目（`clientAsked`），轮次让出槽位等待；设备从事件流或 `clientTool/list` 看到指给自己的条目，执行后用 `clientTool/result` 提交，轮次接着跑。声明了 `describe` 的工具先让设备说明这次调用会碰什么（`clientTool/describe`，浏览器给的是 host），按它做权限判定；执行时设备核对标签页还在判定时的站点上，不在就拒绝。条目在库里，断线重连、换设备、服务重启后都还在；2 分钟内没有设备回应，调用失败并告诉模型设备不在线。

## 让桌面端连上

**新服务器用 `admin` 连**：库初始化时建好了 `admin`，桌面端的 token 填 `<operator-token>.admin`，就是管理员。之后的桌面端只能用服务器上已有的身份，或者由运营者在「设置 → 身份」里新建。

**本机或 SSH 隧道**：默认只监听 `127.0.0.1:7777`。桌面端的服务器地址只接受 `wss://`，或者回环地址上的 `ws://`；跨机器直连用 SSH 端口转发（`ssh -L 7777:127.0.0.1:7777 server`）后填 `ws://127.0.0.1:7777`，或者配 TLS 直接填 `wss://`。

**Cloudflare Tunnel**：见 ollupi-desktop 仓库的 [docs/remote-mac-mini.md](https://github.com/0xfakeSpike/ollupi-desktop/blob/main/docs/remote-mac-mini.md)。cloudflared 用 `originRequest.httpHostHeader: 127.0.0.1` 改写 Host，就不需要 `--allow-host`；不改写时把域名填进 `--allow-host`。

**直接 TLS**：

```bash
ollupi serve --listen 0.0.0.0:7777 \
  --allow-host ollupi.example.com --allow-origin ollupi \
  --tls-cert /path/cert.pem --tls-key /path/key.pem
```

桌面端的地址填 `wss://ollupi.example.com:7777`（443 端口可省略），网关 token 填 `<secret>.<profile>`，Cloudflare Access 两项留空。

## Cloudflare 沙箱

`ollupi serve` 从 `--home` 下的 `data/cloudflare-sandbox.json` 读取 Cloudflare bridge 凭据。Desktop 保存同一个文件，包含 `url`（HTTPS 地址）和 `token` 两个字符串。迁移到 NAS 时，把文件放到容器使用的 Ollupi 数据目录，保留 `0600` 权限和 Ollupi 进程的读权限。文件中的 token 是明文。

也可在部署时一起设置 `SANDBOX_API_URL` 和 `SANDBOX_API_KEY`。显式地址（包括 `--cloudflare-sandbox`）和环境变量里的 token 一起生效，覆盖文件中的整组凭据。多个沙箱提供者同时配置时，用 `--default-sandbox cloudflare` 把 Cloudflare 设为新身份的默认环境。

- 一个环境一个 Cloudflare sandbox；它的 id 存在环境的 state 里，服务重启后按 id 找回，删除环境会删掉它。
- 命令走 `/exec`（SSE，流式）；文件走 `/file/{path}` 的 GET/PUT（路径在 `/workspace` 内、不带前导斜杠）；`stat`、列目录、建目录、移动是在沙箱里跑 `stat`、`find`、`mkdir`、`mv`，镜像里要有 coreutils 和 findutils。
- 终端走 `/pty`（WebSocket：二进制帧是输入/输出，文本帧是 `resize`/`exit`）；新环境默认在 `/workspace`，`--cloudflare-root` 可改。
- 完全权限的命令可以跑（容器就是边界，`CanEscalate` 为 true）；MCP server 需要裸 stdin/stdout 的进程，PTY 不是合适的通道，仍不支持。
- bridge 还有 `/running`（探活）、`/session`（工作目录/环境变量作用域）、`/persist` 与 `/hydrate`（工作区 tar）。workspace 持久化可以先靠后两个。
- Cloudflare 的容器磁盘是临时的：sandbox 一旦没了，里面的工作区文件也就没了，重要文件不要只放在沙箱里。

## 模型

新服务器里没有模型：模型服务和密钥属于部署的数据库，由运营者连上来后在「设置 → 模型」里添加，保存即生效，不用重启。在那之前新会话发不出去（没有可用的模型）。

## 数据与限制

- `--home` 下的 `data/` 保存 SQLite 数据库，`attachments/` 保存附件。工作区路径由提供者决定。Desktop 和独立 Ollupi 共用 `data/cloudflare-sandbox.json` 中的 Cloudflare bridge 凭据。
- 沙箱的命令、文件和终端能力由提供者决定。Desktop 回环 runner 的本机执行受 macOS Seatbelt 约束，部署在内网的 Mac runner 提供预配置作业和工作区文件读取。
- 不要用 root 跑。
- `home/data` 里是模型密钥和所有身份的数据：备份它，别把它放进任何工作区。
- 服务器不会自己重启；用 launchd 托管它，`SIGTERM` 会让它写完当前状态再退出。
