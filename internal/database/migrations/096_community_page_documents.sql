ALTER TABLE site_settings
    ADD COLUMN community_contact_email text NOT NULL DEFAULT '' CHECK (char_length(community_contact_email) <= 254),
    ADD COLUMN community_faq text NOT NULL DEFAULT $faq$## 如何找到感兴趣的讨论？

从首页浏览最新主题，或进入节点广场按分类查找。已知关键词时，可以用顶部搜索查找相关主题。

## 怎样发布一个容易得到回复的主题？

先搜索是否已有类似讨论。新主题请选择合适的节点，用标题概括问题，并在正文写清背景、环境、已尝试的方法和期望结果。分享代码或日志前，请移除密钥和个人信息。

## 如何参与已有讨论？

登录后可以回复开放的主题。针对某条回复发表评论时，使用该回复旁边的「回复」按钮。想持续了解进展，可以在主题页调整通知设置。

## 遇到违规内容怎么办？

使用内容菜单中的举报功能，把相关位置和原因提交给站务团队。如果需要咨询账号或站点问题，可以通过关于页查找联系渠道。

## 如何调整我的资料和隐私？

登录后从右上角头像进入个人设置。你可以更换资料、设置个人信息的可见范围，并管理屏蔽的成员或节点。$faq$ CHECK (char_length(community_faq) <= 20000),
    ADD COLUMN community_terms text NOT NULL DEFAULT $terms$## 账号与使用资格

请妥善保管账号凭据，及时处理异常登录，避免冒用他人身份，或用多个账号规避社区的管理措施。注册时展示的条款适用于账号创建。

## 发布内容

请发表你有权分享的文字、图片、代码和链接。引用他人内容时注明来源，并遵守原内容的许可要求。公开节点中的主题和回复可供访客浏览。

## 社区管理

发帖、回帖和使用私信时应遵守社区准则。站务团队可按内容和情节采取移动、关闭、隐藏或删除内容，以及限制账号发言等措施。需要了解处理原因时，可通过关于页联系站务团队并附上相关链接。

## 外部链接与交易

访问外部网站、安装软件或参与成员之间的交易前，请自行核实来源与风险。本站的讨论和用户分享可作为参考。$terms$ CHECK (char_length(community_terms) <= 20000),
    ADD COLUMN community_privacy text NOT NULL DEFAULT $privacy$## 账号与安全信息

站点使用用户名等账号资料提供登录和社区功能。注册或设置邮箱时提供的邮箱可用于验证身份和接收已启用的通知。为维持登录状态和保护账号，站点使用会话 Cookie，并处理登录记录、IP 地址和浏览器信息。

## 公开内容与可见性

公开节点中的主题、回复及作者身份可供访客阅读。个人资料的部分展示范围可在隐私设置中调整。使用私信时，消息向会话参与者展示。

## 你的选择

登录后，可在个人设置中管理资料、隐私和通知。处理与账号有关的隐私请求时，请通过关于页联系站务团队。提交请求时请避免附带密码或验证码。$privacy$ CHECK (char_length(community_privacy) <= 20000),
    ALTER COLUMN community_about SET DEFAULT $about$NextBuf 是一个围绕开发、运维和独立项目展开的中文技术社区。这里欢迎分享做过的项目、踩过的坑和用得顺手的开源工具，也欢迎写下还没解决的问题。

我们希望一条讨论在几年后仍能帮到遇到相同问题的人。分享时带上环境和过程，求助时说明试过什么，得到答案后也欢迎补上最终的解决办法。

## 从哪里开始

可以先到节点广场选一个感兴趣的方向，读读近期讨论。想介绍自己的作品，或是记录一次排障过程，可以在对应节点发主题。读到有帮助的经验，也欢迎回帖补充结果或提出问题。$about$,
    ALTER COLUMN community_guidelines SET DEFAULT $guidelines$## 尊重参与讨论的人

围绕观点和证据交流。遇到不同意见时，给对方解释和补充的机会。请勿发布人身攻击、歧视、骚扰或威胁内容。

## 让讨论容易查找和接续

选择合适的节点，使用清楚的标题。已有主题能承接同一个问题时，优先在原主题补充。引用或转载请注明来源，广告和推广请遵守节点规则。

## 保护他人的隐私和权益

未经许可请勿公开他人的联系方式、身份资料或私下对话。发截图或日志之前，请先移除自己的密钥、账号凭据和个人信息。

## 怎样处理问题

发现违规时，可从内容菜单提交举报并说明原因。对处理结果有疑问时，请提供主题链接和具体情况，联系站务团队核对。$guidelines$;

-- Sites that have already edited their community pages keep their existing content and visibility.
UPDATE site_settings SET community_about = DEFAULT
WHERE community_about = '' AND NOT EXISTS (SELECT 1 FROM forum_events WHERE event_type = 'community_pages_updated');
UPDATE site_settings SET community_guidelines = DEFAULT
WHERE community_guidelines = '' AND NOT EXISTS (SELECT 1 FROM forum_events WHERE event_type = 'community_pages_updated');
