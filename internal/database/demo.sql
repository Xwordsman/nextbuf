INSERT INTO users (username, display_name) VALUES
    ('lin', '林舟'), ('riley', 'Riley'), ('mako', 'Mako'),
    ('xiaoyu', '小余'), ('chen', '陈一'), ('nora', 'Nora');

INSERT INTO nodes (slug, name, description) VALUES
    ('building', '项目实战', '记录项目从想法到上线的过程，分享复盘与取舍。'),
    ('engineering', '开发技术', '讨论前后端、数据库与工程实践。'),
    ('toolbox', '工具分享', '分享日常用得顺手的工具、脚本和工作流。'),
    ('lounge', '随便聊聊', '聊聊近况和其他有意思的话题。');

WITH samples (slug, node_slug, username, title, body, age) AS (
    VALUES
    ('start-a-forum', 'building', 'lin', '从零做一个论坛，第一周应该先跑通什么？',
     E'我正在从零做一个小型社区。第一周只想验证一件事：访客打开首页后，能点进一条真实主题读到正文。\n\n目前打算用 Go 渲染页面，PostgreSQL 存储节点、主题和帖子，先把这条阅读路径做通。等它能跑起来，再做登录、发帖和回复。\n\n如果你也做过独立社区，第一周最值得做的一件事是什么？', interval '8 hours'),
    ('postgres-pagination', 'engineering', 'riley', 'PostgreSQL 游标分页遇到相同时间戳时怎么处理？',
     '列表按最后活跃时间排序。如果两行的时间相同，可以把 ID 加到排序和游标里，让两页之间的边界有确定的顺序。', interval '2 hours'),
    ('local-toolkit', 'toolbox', 'mako', '分享几个一直留在我电脑里的命令行工具',
     '我最常用的是 ripgrep、jq 和 fzf。经常连在一起用，从日志里搜关键词，挑出结构化字段，再把结果交互式缩小到一条。', interval '3 hours'),
    ('server-rendering', 'engineering', 'xiaoyu', '给论坛做服务端渲染，首页需要测哪些指标？',
     '除了首字节时间，我想记录最大内容绘制时间、首屏请求数和传输体积。再分别测冷缓存与热缓存，不把两种情况混在一起。', interval '4 hours'),
    ('weekend-build', 'lounge', 'nora', '周末在做什么小项目？来晒一下进度',
     '我给自己的书架做了个小索引，能按作者查书在哪一层。原本只想花一小时，现在已经开始把读过的书也录进去了。', interval '5 hours'),
    ('deploy-notes', 'building', 'chen', '小型站点第一次上线的部署笔记',
     '这次上线只保留了数据库、应用和反向代理。最有用的一步是把备份恢复实际做一遍，确认出了问题有一条走得通的路径。', interval '8 hours'),
    ('sql-plans', 'engineering', 'lin', '看 SQL 查询计划时，你会先看哪几行？',
     '通常先看实际行数与估算有多大差距，再看扫描、排序、循环次数。数据量小的时候顺序扫描也可能是合理选择。', interval '10 hours'),
    ('log-workflow', 'toolbox', 'nora', '本地看服务日志，有没有更顺手的工作流？',
     '目前是先按请求 ID 筛到同一次请求，再按时间排序。发现日志结构统一之后，脚本简化了不少。', interval '13 hours'),
    ('public-forum', 'building', 'mako', '一个社区刚开放时，可以先准备哪些内容？',
     '我打算先发几个能聊起来的问题，示例多一些。等第一批用户用起来，再决定公告、反馈和技术讨论要不要独立成节点。', interval '1 day'),
    ('reading-habits', 'lounge', 'xiaoyu', '你更喜欢按活跃时间还是发表时间看论坛？',
     '看资讯的时候我更习惯按发表时间。讨论多的社区里，按活跃时间能让我更快找到有人正在回复的主题。', interval '26 hours'),
    ('plain-html', 'engineering', 'riley', '普通的 HTML 表单还能解决多少交互？',
     '可链接的列表、分页和基础表单都可以走浏览器原生行为。如果后续需要局部刷新，仍然可以让 HTML 表单作为可用的入口。', interval '30 hours'),
    ('local-backups', 'toolbox', 'chen', '给开发数据库准备一个可重复的备份流程',
     '项目换电脑的时候才意识到自己没有记恢复步骤。这次把备份、恢复和抽查写在同一个说明里，顺便做了一次演练。', interval '36 hours')
), inserted AS (
    INSERT INTO topics (node_id, author_id, slug, title, created_at, last_activity_at)
    SELECT n.id, u.id, s.slug, s.title, now() - s.age, now() - s.age
    FROM samples s JOIN nodes n ON n.slug = s.node_slug JOIN users u ON u.username = s.username
    RETURNING id, author_id, slug, created_at
)
INSERT INTO posts (topic_id, author_id, position, body, created_at)
SELECT t.id, t.author_id, 1, s.body, t.created_at FROM inserted t JOIN samples s USING (slug);

WITH replies (slug, username, position, body, age) AS (
    VALUES
    ('start-a-forum', 'riley', 2, '我会先准备一组像真实站点的数据，包括长标题和多条回复。这样第一天就能看出列表和详情布局哪里需要调整。', interval '7 hours'),
    ('start-a-forum', 'nora', 3, '最好让每条主题一开始就有可分享的网址。有人在群里把链接发给朋友，朋友点开就能看到讨论，这一刻就已经是一个能用的论坛了。', interval '6 hours'),
    ('start-a-forum', 'mako', 4, '同意先做阅读路径。移动端保持帖子正文好读，特别留意长链接和连续英文会不会撑出横向滚动。', interval '5 hours'),
    ('start-a-forum', 'xiaoyu', 5, '翻页也值得早点做。用足够多的种子数据跑一下第二页，再回第一页，能找出只用两三行样例时看不到的问题。', interval '4 hours'),
    ('start-a-forum', 'chen', 6, '我会加一条私有节点的数据做检查，确认访客的列表和直接访问都遵守同一规则。', interval '3 hours'),
    ('start-a-forum', 'lin', 7, '我准备把禁用 JavaScript 后的阅读体验也纳入验收。多谢大家给的具体建议。', interval '40 minutes'),
    ('start-a-forum', 'nora', 8, '可以把这条主题当作上线后的第一个反馈帖，下周回来看哪些假设成立。', interval '32 minutes'),
    ('postgres-pagination', 'chen', 2, '可以用复合索引配合元组比较 `(last_activity_at, id)`。然后拿相同时间戳的记录测一下翻页。', interval '1 hour'),
    ('local-toolkit', 'lin', 2, '我也经常用 ripgrep 来找配置和迁移文件。一个参数就能把搜索范围缩到当前任务。', interval '110 minutes'),
    ('server-rendering', 'riley', 2, '首屏测试可以直接检验 HTML 里是否包含正文，再用浏览器看实际绘制时间。', interval '150 minutes'),
    ('weekend-build', 'mako', 2, '在做一个生成周报的小脚本。现在先实现从 git 记录里取出自己这周的提交。', interval '200 minutes')
)
INSERT INTO posts (topic_id, author_id, position, body, created_at)
SELECT t.id, u.id, r.position, r.body, now() - r.age
FROM replies r JOIN topics t ON t.slug = r.slug JOIN users u ON u.username = r.username;

UPDATE topics t
SET reply_count = summary.reply_count, last_activity_at = summary.last_activity_at
FROM (
    SELECT topic_id, count(*) - 1 AS reply_count, max(created_at) AS last_activity_at
    FROM posts GROUP BY topic_id
) summary
WHERE t.id = summary.topic_id;

UPDATE topics t
SET tags = sample.tags, is_pinned = sample.pinned, is_featured = sample.featured
FROM (VALUES
    ('start-a-forum', ARRAY['Go', 'PostgreSQL', '架构复盘'], true, true),
    ('postgres-pagination', ARRAY['PostgreSQL', '架构复盘'], false, true),
    ('local-toolkit', ARRAY['效率工具', 'Linux'], false, false),
    ('server-rendering', ARRAY['SSR', '前端设计'], false, true),
    ('weekend-build', ARRAY['开源', '前端设计'], false, false),
    ('deploy-notes', ARRAY['Go', 'PostgreSQL', 'Linux'], true, false),
    ('sql-plans', ARRAY['PostgreSQL'], false, false),
    ('log-workflow', ARRAY['Linux', '效率工具'], false, false),
    ('public-forum', ARRAY['开源', '架构复盘'], true, false),
    ('reading-habits', ARRAY['前端设计'], false, false),
    ('plain-html', ARRAY['SSR', '前端设计'], false, false),
    ('local-backups', ARRAY['PostgreSQL', '效率工具'], false, false)
) AS sample(slug, tags, pinned, featured)
WHERE t.slug = sample.slug;

INSERT INTO topic_images (topic_id, position, url, caption)
SELECT t.id, sample.position, '/assets/demo/' || sample.filename, sample.caption
FROM (VALUES
    ('start-a-forum', 1, 'architecture.svg', '设计示例 · NextBuf 服务端直出与事件总线架构图'),
    ('start-a-forum', 2, 'benchmark.svg', '设计示例 · 首屏 LCP 对比图（示意数据）'),
    ('start-a-forum', 3, 'layout.svg', '设计示例 · 三栏响应式界面草图'),
    ('postgres-pagination', 1, 'sql-plan.svg', '设计示例 · PostgreSQL 查询计划'),
    ('postgres-pagination', 2, 'benchmark.svg', '设计示例 · 性能对比图（示意数据）'),
    ('local-toolkit', 1, 'terminal.svg', '设计示例 · ripgrep、fzf 与 jq 命令行工作流'),
    ('server-rendering', 1, 'benchmark.svg', '设计示例 · 首屏 LCP 对比图（示意数据）'),
    ('server-rendering', 2, 'architecture.svg', '设计示例 · 服务端直出架构图')
) AS sample(slug, position, filename, caption)
JOIN topics t ON t.slug = sample.slug;
