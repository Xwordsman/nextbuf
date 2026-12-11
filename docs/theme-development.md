# NextBuf 第三方主题开发

内置默认主题位于 [`internal/themes/default/`](../internal/themes/default/)。`templates/` 是 NextBuf 的页面模板，`static/` 是浏览器资源，两者随程序构建发布。第三方主题仓库使用自己的 `templates/` 和 `assets/`，按下文约定覆盖公开页面的指定区域。可以从 [Paper 示例源码](../examples/themes/paper/) 开始。该示例也随程序打包，供后台下载 ZIP。Paper 把首页和帖子详情改为双栏，为卡片和详情标题提供独立排版，节点页沿用默认布局。

## 目录与清单

```text
paper/
├── theme.json
├── layout.json
├── assets/
│   ├── style.css
│   └── logo.webp
└── templates/
    ├── topic-list-item.html
    ├── topic-card.html
    └── topic-header.html
```

唯一必需文件为 `theme.json`。`id` 使用小写字母、数字及连字符，以字母开头，长度 2 至 40，`default` 留给内置主题。`version` 使用 `1.0.0` 或 `1.0.0-beta.1` 格式，最长 32 字符。`name` 和 `description` 分别最长 60 和 240 字符，`description` 可省略。

```json
{
  "format": 2,
  "themeApi": 1,
  "id": "paper",
  "name": "Paper 阅读主题",
  "version": "1.0.0"
}
```

`layout.json` 可分别配置 `home`、`node`、`topic`。设 `rightSidebar: false` 时，正文区域在桌面端占用腾出的宽度。省略某一项时遵循站点原有布局。

```json
{
  "home": { "rightSidebar": false },
  "topic": { "rightSidebar": false }
}
```

样式入口为 `assets/style.css`。可用相对路径引用同目录中的图片和字体，支持 PNG、JPEG、WebP、GIF 和 WOFF2。资源名使用小写字母、数字、连字符或下划线，扩展名前最长 64 字符。可用 `html[data-theme="dark"]` 调整深色模式。跟随系统时，根元素使用 `data-theme="system"`，主题可在 `@media (prefers-color-scheme: dark)` 中为 `html[data-theme="system"]` 应用同一套深色样式。主题样式在公开论坛页加载，建议用主题自己的类名约束样式作用范围。

主题自行渲染头像时，可使用 `border-radius: var(--avatar-radius, 50%);` 跟随站点的头像形状设置。默认圆形为 `50%`，方形为 `0px`。

## 模板区域与数据

| 文件 | 渲染位置 |
| --- | --- |
| `topic-list-item.html` | 列表模式每条主题的内容 |
| `topic-card.html` | 卡片模式每张主题卡片的内容 |
| `topic-header.html` | 公开帖子详情的标题和发布信息 |

每个文件独立启用。缺省或渲染失败的区域使用对应的内置模板。Go 负责导航、置顶条、分页、节点返回链接、正文、回复与时间轴。自定义列表项或卡片时，作者可按下表重新排布这些区域内的字段。

| 字段 | 值 |
| --- | --- |
| `.Title`、`.TopicURL` | 标题及主题链接。在搜索列表中，链接可指向匹配的楼层。宿主按会员偏好为对应链接设置新标签页行为 |
| `.Author`、`.AuthorURL`、`.AvatarURL` | 发帖者显示名、个人主页及头像地址 |
| `.Node`、`.NodeURL` | 节点名称及地址 |
| `.Created`、`.CreatedISO` | 按站点设置展示的发帖时间及 ISO 时间 |
| `.Excerpt` | 列表中最长 240 个字符的纯文本摘要 |
| `.Replies`、`.Views`、`.Featured` | 回复数、浏览数及精华状态 |
| `.LastReply`、`.LastReplyISO`、`.LastReplyAuthor` | 最后回复的展示时间、ISO 时间及回复者，暂无回复时为空 |
| `.Assets` | 带尾部斜杠的主题资源目录，可写作 `{{.Assets}}logo.webp` |

模板使用字段、`if` 和 `else`。Go 会转义字段并校验输出。可用标题、文本、列表、图片和链接等展示标签。链接和图片使用站内绝对路径，交互行为由 NextBuf 提供。模板包允许以上清单、布局、模板、样式和素材文件。ZIP 和解压后文件总计均以 4 MiB 为上限，最多 64 个文件。模板、样式表及单个素材分别以 24 KiB、128 KiB 和 2 MiB 为上限。

```html
<div class="paper-item">
  <h2><a href="{{.TopicURL}}">{{.Title}}</a></h2>
  {{if .LastReply}}<time datetime="{{.LastReplyISO}}">{{.LastReply}}</time>{{end}}
</div>
```

## 本地编辑与预览

将示例复制到自己的目录。使用本机开发数据库，从 NextBuf 仓库根目录启动服务。

```powershell
Copy-Item -Recurse .\examples\themes\paper ..\paper
$env:NEXTBUF_THEME_DEV_DIR = (Resolve-Path ..\paper).Path
$env:NEXTBUF_ADDR = '127.0.0.1:8223'
go run ./cmd/nextbuf serve
```

登录超级管理员后，在[主题管理](http://localhost:8223/admin/extensions/themes)点「预览本地主题」。保存主题目录中的文件并刷新浏览器即可看到变化。预览仅对发起操作的管理员会话开放，30 分钟后退出。可以分别查看首页、节点页和帖子详情，测试列表、卡片、明暗模式及翻页。

## 打包与安装

使用已构建的 NextBuf 程序，或在 NextBuf 源码仓库运行下方命令。打包会校验清单、文件和模板，可独立于数据库执行。

```powershell
go run ./cmd/nextbuf theme pack ..\paper ..\paper-1.0.0.zip
```

将 ZIP 上传到「插件主题 → 主题管理」。安装后可预览，再点「启用」切换前台。发布更新时保留同一 `id` 并递增 `version`。保留旧版本即可随时回退，也可点「恢复默认」启用内置主题。导出的 ZIP 可在其他兼容 `themeApi: 1` 的 NextBuf 实例安装。迁站或恢复备份时，将 PostgreSQL 数据与 `NEXTBUF_THEME_DIR` 配套保存。

## 用 GitHub Actions 发布

在主题仓库的 Actions 变量中配置 `NEXTBUF_REPOSITORY` 和 `NEXTBUF_REF`，指向包含 `theme pack` 命令的 NextBuf 仓库与固定提交或标签。在主题仓库创建 `.github/workflows/release.yml`。以下示例以仓库根目录为主题目录，推送 `v1.0.0` 这样的标签会打包并把 ZIP 附到对应的 GitHub Release。发布前将 `theme.json` 的版本同步到该标签。

```yaml
name: Release theme
on:
  push:
    tags:
      - 'v*'
permissions:
  contents: write
jobs:
  release:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          persist-credentials: false
      - uses: actions/checkout@v4
        with:
          repository: ${{ vars.NEXTBUF_REPOSITORY }}
          ref: ${{ vars.NEXTBUF_REF }}
          path: .nextbuf
          persist-credentials: false
      - uses: actions/setup-go@v5
        with:
          go-version-file: .nextbuf/go.mod
          cache-dependency-path: .nextbuf/go.sum
      - name: Validate and pack theme
        working-directory: .nextbuf
        run: |
          version="$(jq -r .version "$GITHUB_WORKSPACE/theme.json")"
          test "$GITHUB_REF_NAME" = "v$version"
          go run ./cmd/nextbuf theme pack "$GITHUB_WORKSPACE" "$RUNNER_TEMP/theme-$version.zip"
      - name: Publish theme
        env:
          GH_TOKEN: ${{ github.token }}
        run: |
          gh release create "$GITHUB_REF_NAME" "$RUNNER_TEMP/theme-${GITHUB_REF_NAME#v}.zip" --verify-tag --generate-notes
```
