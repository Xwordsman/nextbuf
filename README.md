# NextBuf

NextBuf 是一个用 Go 和 PostgreSQL 构建的论坛。首次部署通过网页向导创建管理员。访客可以浏览公开内容，成员登录后可以发主题、回复和编辑自己的内容，管理员可以在主题页管理讨论。

## Docker 部署

服务器需要 Docker Engine 和 Docker Compose v2。GitHub Actions 构建适用于 `linux/amd64` 和 `linux/arm64` 的镜像。`ghcr.io/Xwordsman/nextbuf:latest` 指向最新的 Go 正式版，预发布版使用自己的版本标签。新安装从版本发布页下载 `compose.yml` 和 `.env.example`。

```sh
mkdir -p nextbuf && cd nextbuf
curl -fsSLO https://raw.githubusercontent.com/Xwordsman/nextbuf/v2.0.2/compose.yml
curl -fsSLO https://raw.githubusercontent.com/Xwordsman/nextbuf/v2.0.2/.env.example
cp .env.example .env
chmod 600 .env
```

在 `.env` 中分别填写 `NEXTBUF_DB_PASSWORD` 和 `NEXTBUF_REDIS_PASSWORD`。每个密码都可以用一次 `openssl rand -hex 24` 独立生成。启动服务后打开本机的 `http://localhost:8223/`，填写站点名称并创建管理员。

```sh
docker compose pull
docker compose up -d --wait
```

Compose 默认只将论坛端口发布到宿主机的 `127.0.0.1:8223`。在远程服务器上首次安装时，可以用 `ssh -L 8223:127.0.0.1:8223 user@server` 把安装向导转发到本机。安装完成后配置 HTTPS 反向代理，保留原始 `Host`，并在后台的「网站域名」填写公开 HTTPS 地址。代理应允许服务端事件流持续传输，用于接收实时的新帖和回复。PostgreSQL 通过 Compose 内部网络连接。

临时通过服务器 IP 和端口直连测试时，可以在 `.env` 中设置 `NEXTBUF_HTTP_SESSION_ADDR=192.0.2.10:8223`，并按部署需要发布端口。会话 Cookie 仅对填入的 IP 和端口允许明文 HTTP。HTTP 会以明文传输账号密码和会话 Cookie，正式站点使用 HTTPS。切换 HTTPS 后清除此配置并重建应用容器。

### 持久化与升级

官方 Compose 包含 Redis，用于缓存公开主题列表右侧的社区统计，缓存保留 30 秒。Redis 使用密码认证，只通过 Compose 内部网络访问。缓存可在重启后随请求重建，运行中 Redis 不可用时论坛从数据库读取统计。

| Compose 卷 | 内容 |
| --- | --- |
| `nextbuf-postgres` | PostgreSQL 数据，包括账号、主题、站点设置和插件配置 |
| `nextbuf-uploads` | 上传的附件、头像及图片 |
| `nextbuf-data` | 安装的主题和第三方插件文件 |

升级前备份数据库、上传、主题插件数据和 `.env`。使用 `latest` 时执行 `docker compose pull nextbuf` 和 `docker compose up -d --wait` 来获取并启动最新正式版。需要固定版本时，在 `.env` 中把 `NEXTBUF_IMAGE` 设为对应的版本标签，再执行同样的命令。程序启动时应用数据库迁移。日常重启保留三个数据卷。`docker compose down --volumes` 会删除这些卷，只适用于要清空的环境。

从 Go 版 `v2.0.0` 升级时，将新 `compose.yml` 更新到原部署目录，沿用原 Compose 项目名、数据库密码和数据卷。在原 `.env` 追加 `NEXTBUF_REDIS_PASSWORD`，然后执行 `docker compose pull` 和 `docker compose up -d --wait`。

`v2.0.0` 使用 Go 版的数据库结构。已有 Next.js 或 PHP 站点需要单独迁移数据，新安装应使用空库。Next.js 源码和历史版本可以从原仓库查看。 [旧版源码](https://github.com/Xwordsman/nextbuf/tree/legacy/nextjs) · [旧版 v1.0.2](https://github.com/Xwordsman/nextbuf/releases/tag/v1.0.2)

## 本地启动

需要 Go 1.26 或更新版本，以及一个可连接的 PostgreSQL 数据库。先在 PostgreSQL 中创建一个空的 `nextbuf` 数据库。使用 Docker 时，可以用下面的命令在本机启动开发数据库。

```powershell
docker run -d --name nextbuf-postgres -e POSTGRES_USER=nextbuf -e POSTGRES_PASSWORD=nextbuf -e POSTGRES_DB=nextbuf -p 127.0.0.1:5432:5432 postgres:17
```

在仓库根目录执行以下命令，连接配置按本地 PostgreSQL 实例调整。

```powershell
$env:DATABASE_URL = 'postgres://nextbuf:nextbuf@127.0.0.1:5432/nextbuf?sslmode=disable'
go run ./cmd/nextbuf serve
```

直接运行 Go 二进制时，可通过 `NEXTBUF_REDIS_ADDR` 和 `NEXTBUF_REDIS_PASSWORD` 接入已有 Redis。未设置 Redis 地址时，主题列表从数据库读取统计。

服务启动时应用数据库迁移。本地预览固定使用端口 `8223`。首次打开首页会进入安装向导。填写站点名称、管理员用户名和密码，完成后可用刚创建的账号登录，并在「综合讨论」节点发第一篇主题。 [本地首页](http://localhost:8223/)

登录成员可以点「发主题」，填写标题和纯文本正文。发布成功后会跳转到主题页，主题也会出现在首页及所属节点的列表和卡片中。

开放注册时，访客从右上角账号菜单或主题页的「回复主题」区进入注册页。若从主题页开始，登录后会回到该主题的回复区。发布成功后，当前主题页会加载并定位新回复，地址栏保留当前地址。禁用 JavaScript 时，会打开新回复所在的分页。首页的回复数及默认活跃排序也会随之更新。

其他成员回复你的主题时，顶部铃铛会显示未读数。打开通知可以标为已读并跳转到对应楼层，也可以在通知页将当前可见的通知全部标为已读。升级后提交的回复才会生成通知。

作者可从自己的楼层进入编辑表单，首帖支持同时修改主题标题和正文。管理员可在主题页锁定、解锁、隐藏或恢复内容，也可通过原链接打开已隐藏的主题。锁定会关闭新回复，作者仍可编辑自己的可见内容。隐藏回复会保留原楼层，公开的回复数只统计可见回复。

成员可以从主题首帖或回复的「举报」入口填写理由，同一成员对同一内容提交一次。管理员可从头像菜单进入管理后台，在「论坛 → 节点管理」添加、编辑、排序、关闭和删除空节点。

「论坛 → 主题管理」支持按节点、标题、作者用户名、主题 ID 和状态筛选。管理员可以查看与编辑正文、移动节点，以及置顶、设为精华、锁定、隐藏和恢复主题。提升和下沉控制首页及节点默认列表中的顺序。移入回收站会保留主题、楼层、附件、互动和积分流水，主题从公开页面和公开附件中消失，管理员可以筛选回收站并恢复。永久销毁需要输入主题 ID 确认，随后主题和楼层失效，相关上传文件由后台清理。

首次安装期间使用默认的本机监听，完成后再开放外部访问。对外部署可通过 `NEXTBUF_ADDR` 指定监听地址。使用 HTTPS，反向代理保留原始 `Host`，以支持表单来源检查与登录 Cookie。

对外访问的 HTTPS 地址填在后台的「网站域名」。应用用它生成规范网址、分享链接、网站地图和注册激活链接。域名的 DNS 解析、HTTPS 证书和反向代理由部署环境配置。本机预览可将网站域名留空。

需要演示内容时，在专用开发数据库完成安装后手动运行 `go run ./cmd/nextbuf seed`。需要单独执行数据库迁移时运行 `go run ./cmd/nextbuf migrate`。

## 注册与邮件

在后台「设置 → 邮件设置」填写并开启 SMTP。端口和加密方式由服务商提供，常用的是 587 配合 STARTTLS 或 465 配合隐式 TLS。保存后可使用测试收件邮箱验证 SMTP 连接，也可在「邮件模板」中编辑注册邮件的主题和 HTML。前台邮箱验证还需要在「站点设置」填写网站域名，并在「注册设置」开启邮箱验证激活。

公开注册默认从 TL0 开始，可配置到 TL2。启用邮箱激活后，同一用户名与邮箱至少间隔 60 秒可以重发，重发成功后以新链接为准。注册时设置了条款的，新账号会保存接受时间和对应的版本摘要。

登录页和登录弹窗的「忘记密码？」使用同一套 SMTP 和站点域名配置。会员可以通过已验证的绑定邮箱或从 PHP 迁移的原绑定邮箱收取重置链接。找回密码和密码重置通知的邮件内容均可在「邮件模板」中编辑。

首次安装时，发信服务默认关闭，连接字段留空。升级后，应用在首次保存后台发信服务配置前继续读取 `NEXTBUF_SMTP_URL`、`NEXTBUF_SMTP_FROM`、`NEXTBUF_SMTP_USER` 和 `NEXTBUF_SMTP_PASSWORD`。后台保存后立即使用已保存的配置。通过后台填写的授权码随 PostgreSQL 数据一同保存。

默认按 HTTP 连接的远端地址统计注册次数。通过反向代理部署时，可用 `NEXTBUF_TRUSTED_PROXIES` 配置代理地址，填写逗号分隔的 CIDR，例如 `127.0.0.1/32,::1/128`。代理应将实际的下游地址追加到 `X-Forwarded-For`，应用从右向左跳过受信任的代理地址，取第一个客户端地址。

## 安全设置

「设置 → 安全设置」提供后台入口验证、登录失败锁定、管理员双重认证、IP 黑名单及发帖内容过滤。登录锁定和 IP 黑名单共用 `NEXTBUF_TRUSTED_PROXIES` 解析来源地址。

启用 Cloudflare Turnstile 时，在「站点设置」填写网站域名，并为应用进程设置 `NEXTBUF_TURNSTILE_SITE_KEY` 和 `NEXTBUF_TURNSTILE_SECRET_KEY` 后重启。Turnstile 小组件需允许该网站的主机名。随后在「安全设置」中选择仅注册验证，或同时用于注册和登录。

## 开发

运行 `go test ./...` 和 `go vet ./...` 检查项目。开发约定与设计依据见 [AGENTS.md](AGENTS.md) 和 [社区开发技术规范](docs/community-development-spec.md)。

### 源码目录

| 目录 | 职责 |
| --- | --- |
| `cmd/nextbuf/` | 程序入口，处理启动、迁移、导入演示数据和主题打包命令。 |
| `internal/database/` | PostgreSQL 迁移及演示数据导入，SQL 迁移放在 `migrations/`。 |
| `internal/forum/web/` | 论坛 HTTP 入口、会话、权限、页面渲染和跨模块事务。`feed.go` 处理列表，`thread.go` 处理详情，`admin_*.go` 按后台功能组织。 |
| `internal/forum/topics/` | 节点、主题、回帖查询和可见性筛选。 |
| `internal/forum/messages/` | 私信会话查询、消息发送和已读记录。 |
| `internal/forum/points/` | 积分配置和账本。 |
| `internal/forum/trust/` | 信任等级规则、评估和等级变更。 |
| `internal/forum/badges/` | 自动徽章评估和发放。 |
| `internal/forum/media/` | 附件展示信息、图片处理、水印和待删除文件清理。 |
| `internal/forum/mail/` | SMTP 发送和邮件模板渲染。 |
| `internal/forum/pagination/` | 数字分页和游标分页。 |
| `internal/plugins/` | 插件模块。各内置插件的源码放在独立子目录，随程序一起构建。该模块也负责第三方插件包的校验、导入和版本管理。 |
| `internal/themes/` | 主题模块，包含内置默认主题，以及第三方主题的校验、打包、存储和模板片段渲染。 |
| `internal/themes/default/` | 默认主题源码。`templates/` 包含前台、安装和登录模板，`templates/admin/` 存放后台模板，`static/` 存放 CSS、JavaScript 和图标字体。 |
| `examples/themes/` | 给主题作者参考的示例源码，`paper/` 可直接打包，`compact.json` 演示 JSON 外观主题。 |
| `docs/` | 项目开发规范和主题开发指南。 |

内置页面由 Go 的 `html/template` 渲染。模板、静态资源和示例主题通过 `go:embed` 打包进可执行文件，修改后重新运行 `go run ./cmd/nextbuf serve` 或重新构建即可。

第三方主题可在独立仓库开发。运行 `nextbuf theme pack` 生成 ZIP，再到后台「插件主题 → 主题管理」安装。目录结构、本地预览和 GitHub Actions 发布流程见[第三方主题开发指南](docs/theme-development.md)。
