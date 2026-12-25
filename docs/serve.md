# 把 ollupi 跑成一个服务器

`ollupi serve` 在一台机器上跑一个完整的 ollupi 部署：网关和会话调度。命令与文件操作交给配置好的外部沙箱提供者。桌面端把它的地址和 token 注册成一个服务器，就能连过去；一个服务器可以被多台桌面端使用。

Desktop 的「在这台 Mac 上开始」会启动独立的 Ollupi 和 Mac Sandbox 进程。连接远程部署时，Desktop 直接用服务器地址和 token。桌面端的内置浏览器是它作为设备声明的工具（见下面「设备的工具」），连哪台服务器都能用。

## 启动

先选一个独立运行的执行服务。只启动网关、没有提供者时会报 `configure an external sandbox`。下面以同机 Mac runner 为例。用普通账户运行，确保 runner 已启用 `manageWorkspaces`，并禁止读取引擎数据目录。具体配置见 [Mac mini 示例](https://github.com/0xfakeSpike/ollupi-desktop/blob/main/docs/remote-mac-mini.md)。

### 首次启动

在当前 shell 设置 `OLLUPI_SANDBOX_TOKEN` 为 runner 使用的密钥。先验证 runner 返回 200。准备 Go、C 编译器、OpenSSL 并将 Go 安装目录加入 PATH。网关和运营者密钥各生成一次，执行最后一行前私密保存，后续启动复用。

```bash
go install -tags sqlite_fts5 github.com/0xfakeSpike/ollupi/cmd/ollupi@v0.35.39
export OLLUPI_MAC_SANDBOX_TOKEN="${OLLUPI_SANDBOX_TOKEN:?Set the runner token}"
export OLLUPI_MAC_SANDBOX_URL=http://127.0.0.1:59191
export OLLUPI_MAC_SANDBOX_MODE=workspace
curl -i -H "Authorization: Bearer $OLLUPI_MAC_SANDBOX_TOKEN" "$OLLUPI_MAC_SANDBOX_URL/health"

export OLLUPI_GATEWAY_TOKEN="$(openssl rand -hex 32)"
export OLLUPI_OPERATOR_TOKEN="$(openssl rand -hex 32)"
ollupi serve --home "$HOME/.ollupi-server" --listen 127.0.0.1:7777 --allow-origin ollupi
```

使用 Cloudflare bridge 时，跳过 Mac 变量及健康检查。先在 Desktop 保存 bridge 连接，停止源服务后将部署库复制到新目录的 `data/deployment.sqlite`，保留私有权限。不要覆盖已有部署库。NAS、launchd 和直接 TLS 示例都需要先满足提供者与密钥前提。下文路径相对于选定的 `--home`。

启动后打印：

```
ollupi serve
  address   ws://127.0.0.1:7777/
  profiles  admin
  tokens    a gateway token, a dot and a profile, e.g. <secret>.admin
```

另开终端运行 `curl -i http://127.0.0.1:7777/healthz`，预期 200。用 Desktop 连接并添加模型后，在默认工作区请求只读列目录，核对工具结果。仅网关健康无法验证沙箱和模型。

token 不打印：它就是启动时给的 `OLLUPI_GATEWAY_TOKEN` 或 `OLLUPI_OPERATOR_TOKEN`。一个连接的 token 是「密钥.身份」：点前面是密钥，点后面是库里已有的身份；密钥里不能有点。

- 网关 token：以普通用户身份连接。能用模型、会话、工作区，不能改所有身份共用的模型目录，也不能新建身份。
- 运营者 token：同时是运营者，可以改模型、新建和命名身份。只给完全信任的桌面端。

服务器第一次启动、库里还没有身份时，会初始化一个 `admin` 身份（显示名 Admin）。用运营者 token 连 `<operator-token>.admin` 就是管理员。注意管理员权限来自运营者 token，不是这个身份：同一个 `admin` 用普通 token 连，就只是普通用户。之后别的身份由运营者在桌面端的「设置 → 身份」里新建，id 是新的 uuid；token 只认库里已有的身份。

同一密钥可以搭配不同的已有身份。不要把共享密钥当成个人账号凭据发给互不信任的人。需要独立用户认证时在宿主接入自己的认证逻辑。

## 独立 Linux 工作区

使用包含 Linux Provider 的引擎构建和 [ollupi-sandbox-linux](https://github.com/ollupi/ollupi-sandbox-linux) 的默认构建。为单个身份和环境分配独立容器或虚拟机、私有任务目录及资源上限。先按 runner 文档设置随机的 `OLLUPI_SANDBOX_TOKEN`，启动 `ollupi-sandbox-linux -root /app -port 59192`。在同一网络命名空间内启动引擎，沿用前面的网关和运营者密钥。

```bash
export OLLUPI_LINUX_SANDBOX_URL=http://127.0.0.1:59192
export OLLUPI_LINUX_SANDBOX_TOKEN="${OLLUPI_SANDBOX_TOKEN:?Set the runner token}"
export OLLUPI_LINUX_SANDBOX_USER=admin
ollupi serve --default-sandbox linux --home "$HOME/.ollupi-linux" --listen 127.0.0.1:7777
```

连接仅在当前进程有效，不写入部署库。远程地址需 HTTPS。允许的身份默认为 `admin`，runner 启动后绑定第一个环境 ID。目录不会随会话关闭而删除。不要把同一目录交给多个身份或环境。此模式不提供桌面本地目录选择、交互终端或自动克隆。只使用严格模式，Harbor 一次性容器模式仅供隔离评测。

## NAS Docker

[Ollupi Releases](https://github.com/0xfakeSpike/ollupi/releases) 为 Linux 的 `amd64` 和 `arm64` 提供 Docker 镜像。可从 `ghcr.io/0xfakespike/ollupi:<版本>` 拉取，或下载与 NAS 架构相符的 `.docker.tar.gz` 并运行 `docker load -i <镜像文件>`。镜像归档加载后使用相同的镜像名和版本标签，无需访问镜像仓库。

创建仅你可读的 `ollupi.env`，在其中设置两个不同的 `OLLUPI_GATEWAY_TOKEN` 与 `OLLUPI_OPERATOR_TOKEN`。使用 Cloudflare bridge 时，确保数据卷的 `data/deployment.sqlite` 已包含保存的连接。使用 Mac runner 时，也可以通过下文的 Mac runner 连接变量配置。

```bash
docker volume create ollupi-data
docker run -d --name ollupi --restart unless-stopped \
  --publish 127.0.0.1:7777:7777 \
  --volume ollupi-data:/var/lib/ollupi \
  --env-file ./ollupi.env \
  --pull never ghcr.io/0xfakespike/ollupi:<版本>
```

运行前先拉取或加载镜像，再把 `<版本>` 替换成对应的发布标签。数据卷 `/var/lib/ollupi` 包含 SQLite 数据库和附件。若改用 NAS 的共享目录挂载，目录需允许容器的 UID/GID `10001:10001` 读写，同时保留凭据文件的私有权限。

用反向代理提供 HTTPS/WebSocket，或用 SSH 隧道访问上面的回环端口。镜像运行 Ollupi 后端，Agent 的命令和文件操作仍由配置好的 Cloudflare sandbox、外部 Mac 或 Linux runner 执行。

## 参数

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--home` | `$OLLUPI_HOME` 或 `~/.ollupi` | 用户与运行状态、部署配置和附件；工作区文件由外部 Sandbox Provider 保存 |
| `--listen` | `127.0.0.1:7777` | 网关监听的地址。默认只监听本机；要直接对外就换成 `0.0.0.0:7777` 或具体的网卡地址，并用 `--allow-host` 放行访问它的 Host |
| `--allow-host` | 空 | 除 `localhost`、`127.0.0.1`、`::1` 之外，还接受哪些 Host 名（不带端口），逗号分隔；反向代理不改写 Host 时用 |
| `--allow-origin` | 空 | 除本机之外，还接受哪些 WebSocket Origin，逗号分隔。桌面端的页面 Origin 是 `app://ollupi`，所以填 `ollupi` |
| `--tls-cert` / `--tls-key` | 空 | PEM 证书和私钥；两个都给时直接服务 `wss://`，否则是 `ws://` |
| `--gateway-token` / `--operator-token` | 读同名环境变量 | 也可以从参数给；当前实现中参数优先于环境变量。命令行参数在进程列表里能被别的用户看到，因此部署时应使用环境变量 |
| `--starter-skills` | 内置目录 | 指定文件夹可替换默认目录。每个子文件夹包含一个技能，新身份仅给主 agent 分配自定义目录的技能。示例见 `examples/skills` |
| `--no-starter-skills` | 关闭 | 新身份从空目录开始。不能和 `--starter-skills` 同时使用 |
| `--cloudflare-root` | `sandbox_endpoints` 表（根目录缺省为 `/workspace`） | 仅覆盖本次运行的 Cloudflare 工作目录 |
| `--default-sandbox` | 自动选择唯一提供者 | 同时配置多个提供者时指定新身份默认使用的提供者，例如 `mac` 或 `cloudflare` |

### 新身份的默认技能

`ollupi serve` 在创建首个管理员和后续新身份时，离线写入[内置目录](../internal/starters/README.md)的 60 项技能。完整和紧凑主角色共用全部技能。探索、通用、验收子代理分别分配 13、26、9 项，合计覆盖 28 个不同技能。Super Agent 和 Radar 的设置保持不变。使用 `server.New` 嵌入服务时，`Config.StarterSkills` 仍由调用方指定。

启动或升级不会覆盖已有身份、补回已删除的技能或修改角色。可在 Desktop 的「能力 → 技能」中导入、修改或删除。默认安装不会运行脚本或配置外部账号。激活后才把资源放到沙箱，脚本所需运行库、网络服务和权限须另行满足。

### 导入技能资源

`--starter-skills` 和 `skill/parse` 接受任意格式的普通资源文件，扩展名不限，也可以没有扩展名。只有入口 `SKILL.md` 必须是 UTF-8 文本。导入目录时忽略隐藏路径，不跟随符号链接。资源必须使用技能目录内的相对路径。根目录的 `.digest` 留给沙箱缓存使用。

`skill/parse` 接收 Base64 文件，返回可直接交给 `skill/set` 的字段以及跳过的路径。`skill/read` 和 `skill/set` 对每个文件使用 `text` 或 `data` 二选一。前者传 UTF-8 文本，后者传 Base64 原始字节。编辑技能时请保留每个文件的内容、路径和可执行标记。之前版本跳过的文件需要从原始目录重新导入。

激活时文件按原路径写入沙箱。`read_skill_resource` 只分页返回可读文本。图片、字体、Office 模板等二进制文件由脚本或相应的工具直接从沙箱读取。导入和激活不会自动执行文件。

每个技能最多 200 个资源文件，正文和资源合计最多 2 MiB。`SKILL.md` 正文最多 32,768 个字符、500 行。较长的操作细节可以放在相对路径下的 Markdown 文件中，在正文里写明何时读取。

## 在本机常驻：launchd

在 Mac 上让 `ollupi serve` 用户登录后启动、崩了自动重启，用 launchd。[`examples/launchd`](../examples/launchd) 里有一份 plist 和步骤：token 写在 plist 的 `EnvironmentVariables` 里（文件权限设成 600），日志写到 `~/Library/Logs/ollupi`。桌面端的服务器列表里加一项 `ws://127.0.0.1:7777`，token 填 `<operator-token>.<身份>`。

## 设备的工具

一个连接可以在 `initialize` 里说自己来自用户的哪台设备（`device`），并声明这台设备能执行的工具（`tools`），比如桌面端的内置浏览器。这些工具在设备连着时加进这个用户的工具里，从下一次 run 起 agent 就能用；权限判定和审批与别的工具一样。

调用不经同步 RPC：引擎在对话日志里记一条「等设备」的条目（`clientAsked`），轮次让出槽位等待；设备从事件流或 `clientTool/list` 看到指给自己的条目，执行后用 `clientTool/result` 提交，轮次接着跑。声明了 `describe` 的工具先让设备说明这次调用会碰什么（`clientTool/describe`，浏览器给的是 host），按它做权限判定；执行时设备核对标签页还在判定时的站点上，不在就拒绝。条目在库里，断线重连、换设备、服务重启后都还在。说明阶段和执行阶段各等 2 分钟：说明超时表示设备尚未执行；调用已交给设备后才超时则结果未知，模型必须先检查状态再决定是否重试。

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

## 部署配置库

Desktop 和独立 Ollupi 共用 `--home` 下的 `data/deployment.sqlite`。数据库保存所有身份共用的模型目录（`providers`、`provider_models`）和沙箱连接（`sandbox_endpoints`）。

| 记录 ID | 驱动 | 使用场景 |
| --- | --- | --- |
| `cloudflare` | `cloudflare` | Cloudflare bridge，Desktop 和 NAS 都读取 |
| `mac` | `mac-workspace` 或 `mac-jobs` | Ollupi 访问 Mac runner |

沙箱连接保存 URL、token 和可选的根目录。模型 API key 和沙箱 token 以明文保存。迁移到 NAS 时，复制 `deployment.sqlite` 可沿用现有部署配置，保留 `0600` 权限并让 Ollupi 进程可读写。只想迁移用户数据时，可以为 NAS 单独准备部署配置库。

新版首次打开旧数据时，会从 `store.sqlite` 迁出模型目录，并一次性导入旧的 `sandbox-settings.sqlite`。旧沙箱配置文件会保留。更早的 `data/cloudflare-sandbox.json` 仍支持导入。升级前停止 Ollupi 并备份原数据库和附件。回退到旧版本时，恢复升级前的数据库备份。

- Cloudflare 的 URL、Token 和基目录可以在 Desktop 的「设置 → 环境 → Sandbox 服务」一起保存。独立 Ollupi 启动时从 SQLite 的 `cloudflare` 记录读取连接。
- Mac runner 首次配置或更新时传入 `OLLUPI_MAC_SANDBOX_URL` 和 `OLLUPI_MAC_SANDBOX_TOKEN`。使用 GitHub 工作区时，在 runner 配置中设置 `"manageWorkspaces": true`，并在保存连接时提供 `OLLUPI_MAC_SANDBOX_MODE=workspace`。以后省略这些变量即可复用 SQLite 配置。
- Desktop 启动的本机 runner 也使用 `mac-workspace`。可设 `OLLUPI_MAC_SANDBOX_EPHEMERAL=1` 让传入的 Mac runner 连接仅在本次运行生效，保留 SQLite 中已有的连接。交互式终端通过 workspace 服务连接，由 runner 的 `allowTerminal` 配置决定是否开放。
- 同时配置多个 Provider 时，用 `--default-sandbox cloudflare`、`--default-sandbox mac` 或 `--default-sandbox linux` 指定新身份的默认环境。

## Cloudflare 沙箱

- 一个环境一个 Cloudflare sandbox；它的 id 存在环境的 state 里，服务重启后按 id 找回，删除环境会删掉它。
- 命令走 `/exec`（SSE，流式）；文件走 `/file/{path}` 的 GET/PUT（路径在 `/workspace` 内、不带前导斜杠）；`stat`、列目录、建目录、移动是在沙箱里跑 `stat`、`find`、`mkdir`、`mv`，镜像里要有 coreutils 和 findutils。
- 终端走 `/pty`（WebSocket：二进制帧是输入/输出，文本帧是 `resize`/`exit`）。环境基目录默认是 `/workspace`，可以设为 `/workspace` 下的子目录。自定义子目录会在环境首次打开时创建。
- 完全权限的命令可以跑（容器就是边界，`CanEscalate` 为 true）；MCP server 需要裸 stdin/stdout 的进程，PTY 不是合适的通道，仍不支持。
- bridge 还有 `/running`（探活）、`/session`（工作目录/环境变量作用域）、`/persist` 与 `/hydrate`（工作区 tar）。workspace 持久化可以先靠后两个。
- Cloudflare 的容器磁盘是临时的：sandbox 一旦没了，里面的工作区文件也就没了，重要文件不要只放在沙箱里。

## 模型

空的部署配置库没有模型。运营者连上来后从侧边栏打开「模型」，添加模型服务和密钥；保存即生效，不用重启。在那之前新会话发不出去（没有可用的模型）。

## 数据与限制

- `data/store.sqlite` 保存用户数据和运行状态，`data/deployment.sqlite` 保存沙箱连接和模型目录，`attachments/` 保存附件。工作区路径由提供者决定。
- GitHub 项目不是固定在一个环境里的路径：第一次在某个环境使用时，会在该环境根目录的 `repositories/<owner>/<repository>` 下创建或复用受管检出；会话会固定使用它创建时所选环境的那一份。登记项目时导入的已有 checkout 会先复制到受管位置，原目录不会被删除。
- 沙箱的命令、文件和终端能力由提供者决定。Mac runner 的受限命令通过 macOS Seatbelt 执行。`mac-workspace` 模式支持 GitHub 工作区的检出、命令和文件操作，`mac-jobs` 模式支持预配置作业和工作区文件读取。
- 不要用 root 跑。
- `home/data` 里是模型密钥和所有身份的数据：备份它，别把它放进任何工作区。
- 服务器不会自己重启；用 launchd 托管它，`SIGTERM` 会让它写完当前状态再退出。
