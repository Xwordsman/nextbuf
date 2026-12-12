# PHP 版插件迁移字段映射

本次对齐覆盖旧站启用的 12 个插件，并为已停用的 AI 虚拟会员补充账号映射。以下源表名省略站点的 MySQL 表前缀。Go 启动时执行数据库结构升级，`cmd/php-migrate` 负责导入 PHP 业务数据和归档。2026 年 12 月 11 日已按最终快照导入并切换生产环境。[全量迁移清单及对账结果](php-full-migration.md)

## 导入顺序

1. 导出插件配置、相关表及积分流水，记录数据快照时间、来源时区和各表记录数。先建立会员、节点、主题、回帖的旧 ID 到新 ID 映射。旧时间戳转为 UTC，签到日期按旧站计日时区保留。字段中的 `0` 先按源字段语义识别为系统用户、无期限、无关联或真实数值。
2. 先导入设置和主记录，再导入关联记录、流水和仍有效的队列。以来源表和来源主键标识每条记录，保证重跑不会新增重复的订单、选票、金币流水等业务记录。原资料无法满足目标约束时逐项报告，资金、处罚和授权方面的关联缺失需人工核对。
3. 已经结算的金额随历史流水写入，余额使用切换时的对账结果。仍冻结的悬赏、抽奖和红包用原有冻结额接续。待支付订单保留冻结的计价参数，已付款且未成功送达的回调先核对再加入队列。先对样本试跑，再按快照日期核对记录数、余额、冻结额和活跃事务。

## 设置与数据

| 插件 | 旧配置到 Go 字段 | 历史数据、有效状态与异常处理 |
| --- | --- | --- |
| 每日签到 | `reward_min/max` → `checkin_settings.reward/reward_max`，`continuous_bonus_open/continuous_tiers` 保留，`notice_open` → `notify`。本次核对的线上奖励为 3–6，连签阶梯为 `3=1, 7=2, 15=3, 30=4`。 | `checkin` → `daily_checkins`，保留签到日、时间、连签天数，标记 `source=import`。签到金额与 `point_entries` 按原流水的实际入账核对。旧 `reward` 是倍率前金额。排行和 `checkin_user` 的天数可从历史重算。剩余商城倍率权益只导入一次，缺少原到账流水的签到单列。旧排名、IP 和补签卡余额在原数据中留存，补签规则需另行核对。 |
| Markdown 编辑器 | `preview_enabled/fullscreen_enabled/upload_enabled` → `markdown_settings.preview/fullscreen/attachments`。`theme_color=default` 转为空，合法的自定义主题色及表情分组 `key/name/type/items` 经 Go 设置校验后导入。PHP 分组的 `items` 字符串转换为数组，网格用空白分隔，颜文字按行分隔并保留项内空格。 | 主题和回复正文随内容导入，保留 Markdown 或纯文本的原格式。Go Markdown 识别 `[reply]`、`[like]`、`[login]` 和历史 `[hide]`，导入 Markdown 正文时需同步生成公开投影。正文中引用的图片地址随资源迁移，无法解析的颜色、类别、图片链接或缺失文件写入报告。 |
| 小黑屋 | 插件启停、公示访问条件、导航和默认理由 → `blackhouse_settings`。 | `blackhouse` → `member_penalties`。`post/all/login` → `silence/suspend/login`。按原记录保存开始及结束时间、理由、操作人、解除时间和解除理由。永久期限使用 `9999-12-31 00:00:00 UTC`。Go 当前将 `suspend` 和 `login` 的有效期合并到 `users.suspended_until`，`silence` 单独写入 `silenced_until`。解除要求时间和操作人配对。缺失字段的历史记录应归档并报告，状态仍应按旧站已解除或已过期处理。 |
| 在线用户 | `timeout_minutes/sidebar_enable/sidebar_limit/avatar_dot_enable/dot_color/dot_pulse` → `online_users_settings.minutes/hide_sidebar/limit/hide_dot/dot_color/dot_pulse`，两个展示开关取反。 | 已明确的用户公开偏好写 `show_online_status`。`user_online` 记录为即时活动，只在存在对应的有效会话和公开偏好时展示。切站由新会话和访问自然重建 `online_members`，缺少公开偏好时保留 Go 的隐私默认值。 |
| 用户邀请 | 插件启停 → `invite_settings.enabled`，`mode=0/1/2` → `invite_settings.mode=off/optional/required`，买码价格、有效天数、持有码上限、门槛和两端奖励分别映射。 | `invite_code` → `user_invites`，保留原码、系统码标识、邀请人、使用人和有效时间。`0` 未使用，`1` 已核销，`2` 已作废。永久有效使用空期限。仍有效系统码的独立注册奖励写 `registration_reward_override`，已到账奖励从旧流水导入。旧表缺少作废时间时，需由日志或切换时的已作废状态确定停用并标记来源。 |
| 用户卡片 | `hover_delay/leave_delay` 原值写 `user_card_settings`，`show_bio/show_stats/show_trust_level/show_follow_btn/show_message_btn` 取反写对应的 `hide_*`。插件总开关写 `user_card_enabled`。 | 卡片从会员资料、关系、在线隐私、认证和商城查询数据。签名、关注及屏蔽关系随论坛数据导入，无独立卡片历史表。 |
| 身份认证 | `allow_apply/min_trust_level/apply_fee` → `verification_settings.applications_open/min_trust/fee`，黄 V、蓝 V、红 V 名称及各位置开关分别转换。 | `user_verify`、`verify_apply` 对应 `user_verifications`。个人、企业、官方类型与待审核、通过、驳回、撤销状态分别映射，保留公开头衔和审核历史。已生效认证与同一批准申请去重，以有效认证记录决定当前展示。Go 的 `verification_evidence` 和 `verification_documents` 分别保存私有文字材料和图片。申请费取旧流水。 |
| 帖子打赏 | `enable_topic_tip/enable_reply_tip/allow_anonymous` 分别取反写 `tip_settings.disable_topic/disable_reply/disable_anonymous`，面额、费率和快捷留言逐项转换。 | `tip_log` → `post_tips`。保留发收双方、主题或楼层、总额、扣费、实际到账、匿名、留言和时间。源 `reply_id=0` 用主题首帖语义。若帖子找不到，审计报告应保留可核对的旧目标和原流水。 |
| 发帖增强 | 投票、悬赏、抽奖和红包开关及金额限制 → `post_enhance_settings`。旧抽奖的报名费用和发起费用按活动保留。 | `post_enhance_*` → `post_enhancements`、`post_enhancement_members` 及关联流水。四种活动转换见下文。 |
| 积分商城 | 商城开关、推广名额、签到倍率 → `shop_settings`。 | `shop_item` 和 `shop_vanity_uid` 对应 `shop_products`，原靓号分类对应 `number_category`。`shop_user_item` 按数量展开为 `shop_inventory`。结合 `shop_user_profile` 写装备状态、到期时间、UID 金标、独立靓号和剩余签到倍率权益。`shop_promotion` 对应 `shop_promotions`，关联主题和道具。`shop_log` 仅在能对应道具时写 `shop_operations`，其中批量购买可记录数量和总金额。`max_stock=-1` 转为空库存上限。原预览图和特效缺少一一对应关系时保留原数据，并记录显示映射和冲突。 |
| 开放登录（PHP 版 OAuth 开放平台） | 总开关、邮件范围、应用提交门槛、授权门槛、自动审核写入 OAuth 站点设置。`token_expire_days × 1440` → `oauth_application_settings.access_minutes`。 | `oauth_client/code/token/grant` → `oauth_clients/codes/tokens/grants`，保留原客户端、回调地址、授权范围和到期时间，已撤销的授权保持撤销。旧账号绑定、令牌和密钥见下文。 |
| 易支付 | `min_apply_trust_level/auto_approve` 原值映射。`exchange_rate` 和 `fee_rate` 按 Go 的定点单位转换。`fee_target` 开启金库时将原 `treasury_uid` 映射为新会员 ID。 | `epay_merchant/order` → `epay_merchants/orders`。通知尝试次数、原返回内容及送达状态按订单转入 `epay_notifications`。保留外部商户标识、密钥、原订单号、金额与费率，兼容条件见下文。 |

## 发帖增强活动接续

- **投票**按 `sort` 和旧选项 ID 确定稳定的选项顺序，每个旧会员的选项合并为一条 `choices`。单选上限为 1，多选用原 `max_choices`。`is_visible=0` 对应 `public`，`1` 对应 `legacy-after-vote`，投票后、发起人查看时及到期后可见。按原到期时间保存 `deadline`，汇总人数和票数从选票重算。缺少选项的选票单独报告。
- **悬赏**保留原出资人、冻结额、已采纳楼层和结算时间。`status=0` 为 `open`，`1` 为 `settled`。`accepted_position` 取映射后的楼层号。已采纳记录中的回复或收款人缺失时先核对，原结算金额保持历史状态。
- **抽奖**用 `LegacyReply` 保存固定报名文案，`Config.Amount` 保存原每人报名费，每人一张票。两种 `join_type` 的原时间写 `post_enhancements.deadline`，`Config.DrawAt` 留空。`join_type=2` 设置 `LegacyManualDraw=true`。奖项按旧顺序转换，原 `winners_json` 决定获奖者和 `prize_slot`，保留兑奖码且仅对中奖者展示。已开奖活动保持 `settled`。老活动按固定回帖报名和原开奖规则接续。
- **红包**保留总金额和总份数，按旧表的 `remain_amount/remain_num` 写待结算余额和份数。原回帖触发领取，写 `Entry=reply`，按原分配方式转换 `Random`。将 `packets_json` 中未支付的金额按原顺序写 `LegacyPacketShares`，核对金额为正及合计、份数一致。已领记录写参与明细，按原领取顺序写入以保证同额时的手气最佳判定。

## OAuth 和易支付接续核对

- OAuth 将历史授权、未过期令牌和未使用的有效授权码关联至 `oauth_subjects`。`legacy_uid` 保留原会员 UID，旧 `sub` 由 `nb_` 加上 `md5(client_id + "_" + 旧UID + "_oauth")` 的前 24 个十六进制字符组成。客户端密钥及有效令牌和授权码写 SHA-256 散列。确认原 issuer 与回调 URI 后，旧客户端可设置 `legacy_optional_pkce`，已提交的 S256 挑战仍须校验。保留旧发现入口 `/oauth/discovery` 和 `/oauth/openid_configuration`。Go 仅允许回环地址使用 HTTP，切站前应列出仍使用公网 HTTP 回调的旧客户端并确认 HTTPS 地址。切站前还须验证原 JWKS 与签名公钥连续性，以及现有客户端实际登录、授权和撤销。
- 易支付商户状态 `0/1/2/3` 映射为待审核、已生效、已驳回、已禁用。保留对外 PID、签名密钥和 RSA 公钥，导入显式 PID 后把商户 ID 序列推进到现有最大值。订单 `0/1/2` 映射为未付款、已付款、已关闭。金额以原订单的人民币分、金币和手续费保存，新费率适用于后续创建的订单。`exchange_rate` 和 `fee_rate` 各乘以 100 后写入 Go。旧商户 `fee_rate=-1` 使用空值继承全局费率。币种或个性化金币名称需与 Go 的社区金币配置核对。
- 易支付的 PHP 基础表没有回调来源快照。以商户审核通过时的站点与订单资料核实通知及返回地址，再写 `callback_origin`。证据不足时写空字符串并报告，保持需要复核的回调和付款受限制。空值语义保留给已有 Go 订单。待付款、已关闭及重复付款需要对账，迁移时核对历史回调次数、最后返回内容并做真实联调。

## AI 虚拟会员账号接续

- 旧 `ai_agent.uid` 对应 `ai_agent_accounts.legacy_uid`。用论坛用户映射取新 `user_id`，保留历史内容的作者关联，并给核实为虚拟会员的账号设置 `users.is_bot=true`。导入虚拟会员时不复制登录凭据和会话。旧 UID 在 Go 中唯一，账号或节点缺失、重复映射须写入试跑报告。
- 已导入 121 个旧账号的人设及单账号启停标记。最终快照中没有节点偏好，导入器遇到含节点偏好的旧快照会中止，要求先补齐映射。Go 插件及自动回复保持关闭。
- [127](../internal/database/migrations/127_ai_agent_workspace.sql) 在原账号表上增加领域、答复风格和字数上限，沿用 `user_id`、`legacy_uid` 和历史发言归属。原 `persona` 字段仅作历史留存。资格匹配和模型请求使用新配置。已绑定的旧 UID 只读，管理员可在「账号与领域」筛选待分配账号，批量指定领域和节点。
- 旧 `ai_agent_log` 随源表归档，`target_id` 需结合动作解释为主题或回复 ID。Go 的 `ai_agent_jobs` 从实际新建的任务开始。

本地结构升级见 [084](../internal/database/migrations/084_php_plugin_alignment.sql) 和 [085](../internal/database/migrations/085_php_order_and_oauth_compatibility.sql)。开放登录已比对旧签名公钥，并用一枚有效的旧令牌验证原账号标识。开放支付已核对商户和订单，导入时没有待处理订单需要复核回调来源。四个开放登录客户端的完整授权流程和开放支付的真实第三方回调仍待联调。
