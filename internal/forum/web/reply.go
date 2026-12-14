package web

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/markdown"
	"nextbuf/internal/plugins/postenhance"
)

var replySubmissionPattern = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)
var errReplyTarget = errors.New("reply target is unavailable")

type replyForm struct {
	Agent           string
	Agents          []aiagents.ReplyChoice
	Body            string
	Markdown        bool
	Submission      string
	Errors          map[string]string
	Target          int
	TargetName      string
	TargetFloor     int
	Retarget        bool
	uploads         []pendingUpload
	legacyLottery   bool
	purchase        *postenhance.Purchase
	lotterySettings postenhance.Settings
	aiJob           int64
	aiOperator      int64
}

func newReplySubmission() string {
	return rand.Text()
}

type replyOutcome struct {
	Location   string            `json:"location,omitempty"`
	Position   int               `json:"position,omitempty"`
	ReplyCount *int              `json:"reply_count,omitempty"`
	Submission string            `json:"submission,omitempty"`
	Notice     string            `json:"notice,omitempty"`
	Errors     map[string]string `json:"errors,omitempty"`
	Retarget   bool              `json:"retarget,omitempty"`
}

func writeReplyOutcome(w http.ResponseWriter, status int, outcome replyOutcome) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(outcome)
}

func (app *web) submitReply(w http.ResponseWriter, r *http.Request, topic topics.Topic, actor sessionUser, form replyForm, async bool) (replyForm, int) {
	if form.Errors == nil {
		form.Errors = make(map[string]string)
	}
	if actor.ID == 0 {
		form.Errors["form"] = "请先登录，再提交回复。"
		return form, http.StatusForbidden
	}
	if topic.Hidden || topic.Deleted {
		if !async {
			app.problem(w, r, http.StatusNotFound)
		}
		return form, http.StatusNotFound
	}
	uploads, uploadIssue, uploadStatus := app.readUploadForm(w, r, false)
	form.Body, form.Markdown = submittedPostBody(r, false)
	form.Submission = r.PostForm.Get("submission")
	form.Agent = r.PostForm.Get("reply_agent")
	if len(r.PostForm["reply_agent"]) > 1 {
		form.Errors["form"] = "请只选择一个回复身份。"
	}
	if uploadStatus != 0 {
		form.Errors["form"] = uploadIssue
		if !replySubmissionPattern.MatchString(form.Submission) {
			form.Submission = newReplySubmission()
		}
		return form, uploadStatus
	}
	form.uploads = uploads
	if !replySubmissionPattern.MatchString(form.Submission) {
		form.Errors["form"] = "表单标识无效，请重新提交。"
		form.Submission = newReplySubmission()
	}
	if !validPublishText(form.Body, postBodyLimit, true) {
		form.Errors["body"] = "回复最多 20,000 个字符，且不能包含无效字符。"
	}
	if len(form.Errors) > 0 {
		return form, http.StatusUnprocessableEntity
	}
	result, err := app.store.publishReply(r.Context(), topic.ID, actor.ID, form)
	var rate *trustRateError
	var bodyLength *postBodyLengthError
	switch {
	case errors.Is(err, errContentQueued):
		if async {
			writeReplyOutcome(w, http.StatusAccepted, replyOutcome{Notice: err.Error(), Submission: newReplySubmission()})
		} else {
			app.contentQueued(w, r, actor)
		}
		return form, http.StatusAccepted
	case errors.As(err, &bodyLength):
		form.Errors["body"] = bodyLength.Error()
		return form, http.StatusUnprocessableEntity
	case errors.Is(err, errSensitiveContent), errors.Is(err, errInvalidFilteredContent), errors.Is(err, errReviewRejected):
		form.Errors["form"] = err.Error()
		if errors.Is(err, errReviewRejected) {
			form.Submission = newReplySubmission()
		}
		return form, http.StatusUnprocessableEntity
	case errors.Is(err, errUploadQuota):
		form.Errors["form"] = err.Error()
		return form, http.StatusTooManyRequests
	case errors.Is(err, errPostFileLimit), errors.Is(err, errInlineImage), errors.Is(err, errImageReplyText):
		form.Errors["form"] = err.Error()
		return form, http.StatusUnprocessableEntity
	case errors.As(err, &rate):
		form.Errors["form"] = rate.message
		return form, http.StatusTooManyRequests
	case errors.Is(err, aiagents.ErrDisabled), errors.Is(err, errAgentPermission):
		form.Errors["form"] = "当前账号没有切换回复身份的权限。"
		return form, http.StatusForbidden
	case errors.Is(err, aiagents.ErrAccount), errors.Is(err, aiagents.ErrJob):
		form.Errors["form"] = "所选账号不可用，请刷新后重新选择回复身份。"
		return form, http.StatusUnprocessableEntity
	case errors.Is(err, errTrustPermission):
		form.Errors["form"] = "你的账号当前无法发布回复。"
		return form, http.StatusForbidden
	case errors.Is(err, pgx.ErrNoRows):
		if !async {
			app.problem(w, r, http.StatusNotFound)
		}
		return form, http.StatusNotFound
	case errors.Is(err, errTopicLocked):
		form.Errors["form"] = "主题已关闭，无法继续回复。"
		return form, http.StatusConflict
	case errors.Is(err, errReplyTarget):
		form.Target, form.TargetName = 0, ""
		form.Retarget = true
		form.Errors["form"] = "要回复的楼层已无法访问。你可以将这段内容作为主题回复发布。"
		return form, http.StatusUnprocessableEntity
	case errors.Is(err, points.ErrInsufficient):
		form.Errors["form"] = err.Error()
		return form, http.StatusUnprocessableEntity
	case err != nil:
		slog.ErrorContext(r.Context(), "publish reply", "topic", topic.ID, "error", err)
		form.Errors["form"] = "暂时无法保存，请稍后重新提交。"
		return form, http.StatusServiceUnavailable
	default:
		links := currentSite(r).Links
		var activity string
		switch result.packet {
		case postenhance.PacketReplyClaimed:
			activity = "claim"
		case postenhance.PacketReplyEntered:
			activity = "packet-draw"
		}
		author, notice := actor.Username, postEnhanceSuccessMessage(activity)
		if result.agent.ID != 0 {
			author = result.agent.Username
			notice = "已使用「" + result.agent.Name + "」回复。"
		}
		location := firstReplyLocation(r, topic.ID, result.position, author == topic.Username)
		if async {
			writeReplyOutcome(w, http.StatusCreated, replyOutcome{Location: location, Position: result.position, ReplyCount: &result.replyCount,
				Submission: newReplySubmission(), Notice: notice})
			return form, http.StatusCreated
		}
		if activity != "" {
			setPostEnhanceSuccess(w, r, links.TopicPath(topic.ID), actor.ID, activity, 0)
		}
		seeOther(w, r, location)
		return form, http.StatusSeeOther
	}
}

func (links linkSettings) ReplyLocation(topicID int64, position int) string {
	return links.replyPageURL(topicID, position, false) + "#post-" + strconv.Itoa(position)
}

func (links linkSettings) replyPageURL(topicID int64, position int, compose bool) string {
	query := url.Values{}
	if position > 1 {
		query.Set("post", strconv.Itoa(position))
	}
	if compose && position > 1 {
		query.Set("reply-to", strconv.Itoa(position))
	}
	path := links.TopicPath(topicID)
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path
}

func setReplyPageCursor(query url.Values, position int) {
	if after := (position - 1) / topics.PostPageSize * topics.PostPageSize; after > 0 {
		query.Set("after", strconv.Itoa(after))
	}
}

func (links linkSettings) ReplyComposerURL(topicID int64, position int) string {
	return links.replyPageURL(topicID, position, true) + "#reply"
}

const replyTargetFilter = `p.topic_id = $1 AND p.position = $2 AND NOT p.is_hidden
	AND p.deleted_at IS NULL AND p.destroyed_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $3 AND blocked_id = p.author_id)`

type replyResult struct {
	postID        int64
	agent         aiagents.ReplyChoice
	position      int
	replyCount    int
	packet        postenhance.PacketReplyResult
	lotteryJoined bool
}

func (s store) publishReply(ctx context.Context, topicID, actorID int64, form replyForm) (replyResult, error) {
	var result replyResult
	err := s.writeContent(ctx, form.uploads, func(tx pgx.Tx) error {
		var err error
		result, err = publishReplyTx(ctx, tx, topicID, actorID, form, 0)
		return err
	})
	return result, err
}

func publishReplyTx(ctx context.Context, tx pgx.Tx, topicID, actorID int64, form replyForm, reviewID int64) (replyResult, error) {
	var result replyResult
	var job aiagents.Job
	err := func() error {
		settings, err := loadContentWriteSettings(ctx, tx, reviewID)
		if err != nil {
			return err
		}
		if form.legacyLottery {
			enabled, err := postenhance.EnabledForWrite(ctx, tx)
			if err != nil {
				return err
			}
			if !enabled {
				return postenhance.ErrDisabled
			}
		}
		topic, err := lockTopic(ctx, tx, topicID)
		if err != nil {
			return err
		}
		if topic.hidden {
			return pgx.ErrNoRows
		}
		if form.Agent != "" {
			job, err = beginAgentReply(ctx, tx, topic, actorID, form, &result)
			if err != nil || job.Status == "published" {
				return err
			}
			form.aiOperator, form.aiJob, form.Submission = actorID, job.ID, aiagents.Submission(job.ID)
			actorID = job.AgentID
		} else if form.aiOperator != 0 {
			if _, err := aiagents.ChooseReplyAccount(ctx, tx, topic.nodeID, strconv.FormatInt(actorID, 10)); err != nil {
				return err
			}
		}
		if form.legacyLottery && reviewID == 0 {
			prefix := "lottery-reply-" + strconv.FormatInt(topicID, 10)
			form.Submission = prefix
			var rejectedID int64
			err := tx.QueryRow(ctx, `SELECT id FROM content_reviews WHERE author_id=$1 AND kind='reply' AND topic_id=$2
				AND resolution='rejected' AND (submission=$3 OR submission LIKE $3 || '-%') ORDER BY id DESC LIMIT 1`, actorID, topicID, prefix).Scan(&rejectedID)
			if err == nil {
				form.Submission += "-" + strconv.FormatInt(rejectedID, 10)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		err = tx.QueryRow(ctx, `
			SELECT p.id, p.position, t.reply_count FROM posts p JOIN topics t ON t.id = p.topic_id
			WHERE p.topic_id = $1 AND p.author_id = $2 AND p.submission_key = $3
		`, topic.id, actorID, form.Submission).Scan(&result.postID, &result.position, &result.replyCount)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if topic.locked {
			return errTopicLocked
		}
		var lottery postenhance.Activity
		if form.legacyLottery {
			lottery, err = postenhance.Lock(ctx, tx, topicID)
			if err != nil {
				return err
			}
			if lottery.Config.Kind != postenhance.Lottery || lottery.Config.TicketLottery() || lottery.Config.LegacyReply == "" || !lottery.Open() {
				return postenhance.ErrClosed
			}
			var joined, denied bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM post_enhancement_members WHERE topic_id=$1 AND user_id=$2),
				(SELECT is_bot FROM users WHERE id=$2) OR EXISTS (SELECT FROM user_blocks WHERE (user_id,blocked_id) IN (($2,$3),($3,$2)))`,
				topicID, actorID, lottery.OwnerID).Scan(&joined, &denied); err != nil {
				return err
			}
			if denied {
				return errTrustPermission
			}
			if joined {
				return nil
			}
			if reviewID == 0 {
				form.Body = lottery.Config.LegacyReply
				form.Markdown = true
				if !validPublishText(form.Body, postBodyLimit, true) {
					return postenhance.ErrInvalid
				}
			}
		}
		var pointSettings points.Settings
		if form.aiJob == 0 {
			pointSettings, err = points.LoadSettings(ctx, tx)
			if err != nil {
				return err
			}
		}
		var targetAuthor int64
		usersToLock := []int64{actorID}
		if form.aiOperator != 0 {
			usersToLock = append(usersToLock, form.aiOperator, topic.authorID)
		}
		if form.Target > 0 {
			err := tx.QueryRow(ctx, `SELECT p.author_id FROM posts p WHERE `+replyTargetFilter,
				topic.id, form.Target, actorID).Scan(&targetAuthor)
			if errors.Is(err, pgx.ErrNoRows) {
				return errReplyTarget
			}
			if err != nil {
				return err
			}
			usersToLock = append(usersToLock, targetAuthor)
		}
		if form.purchase != nil {
			pointSettings.Enabled = pointSettings.Enabled && form.lotterySettings.LotteryReplyRewards
			if pointSettings.Reply.Mode == "charge" {
				pointSettings.Reply = points.Rule{}
			}
		}
		if !form.legacyLottery && pointSettings.InteractionRewards() && (pointSettings.OwnerAward > 0 || pointSettings.Reply.Mode == "reward" && pointSettings.Reply.Amount > 0 && pointSettings.Reply.Daily > 0) {
			usersToLock = append(usersToLock, topic.authorID)
		}
		if len(usersToLock) > 1 {
			if err := points.LockUsers(ctx, tx, usersToLock...); err != nil {
				return err
			}
		}
		uploadOwner := actorID
		if form.aiOperator != 0 {
			uploadOwner = form.aiOperator
			if err := checkAgentOperator(ctx, tx, form.aiOperator, actorID, topic, targetAuthor); err != nil {
				return err
			}
		}
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		if targetAuthor != 0 {
			restricted, err := restrictedPostAuthor(ctx, tx, targetAuthor)
			if err != nil {
				return err
			}
			if restricted {
				return errReplyTarget
			}
		}
		if err := policy.checkPublish(ctx, tx, actorID, true); err != nil {
			return err
		}
		if reviewID == 0 {
			item := reviewPayload{Body: form.Body, Markdown: form.Markdown, Target: form.Target, LegacyLottery: form.legacyLottery, Purchase: form.purchase, AIJob: form.aiJob}
			if err := filterSubmission(ctx, tx, settings, "reply", form.Submission, actorID, topicID, &item, form.uploads, uploadOwner); err != nil {
				return err
			}
			form.Body = item.Body
		}
		var postID int64
		err = tx.QueryRow(ctx, `
			INSERT INTO posts (topic_id, author_id, position, body, submission_key, reply_to_position, body_markdown, public_body, created_at, lottery_reply, counts_for_trust)
			SELECT $1, $2, COALESCE(max(position), 0) + 1, $3, $4, NULLIF($5, 0), $6, $7, clock_timestamp(), $8, $9
			FROM posts WHERE topic_id = $1
			RETURNING id, position
		`, topic.id, actorID, form.Body, form.Submission, form.Target, form.Markdown, markdown.PublicProjection(form.Body, form.Markdown),
			form.purchase != nil, form.purchase == nil || form.lotterySettings.LotteryReplyTrust).Scan(&postID, &result.position)
		if err != nil {
			return err
		}
		result.postID = postID
		if form.legacyLottery {
			result.lotteryJoined, err = postenhance.Join(ctx, tx, lottery, actorID, postID, policy.level, pointSettings.Enabled, postenhance.Purchase{Tickets: 1}, nil)
			if err != nil {
				return err
			}
			if err = recordForumEvent(ctx, tx, "lottery_joined", topic.nodeID, topic.id, postID, actorID); err != nil {
				return err
			}
		}
		bump := form.purchase == nil || form.lotterySettings.LotteryReplyBump
		if err := tx.QueryRow(ctx, `
			UPDATE topics SET reply_count = reply_count + 1,
				last_activity_at = GREATEST(last_activity_at, (SELECT created_at FROM posts WHERE id = $2)),
				lottery_rank_held = NOT $3 AND (feed_rank_at IS NULL OR lottery_rank_held),
				feed_rank_at = CASE WHEN NOT $3 THEN COALESCE(feed_rank_at, last_activity_at)
					WHEN feed_rank_at = '-infinity' THEN feed_rank_at END
			WHERE id = $1 RETURNING reply_count
		`, topic.id, postID, bump).Scan(&result.replyCount); err != nil {
			return err
		}
		if result.replyCount == nodeHotReplyThreshold {
			if err := recordNodeTopicNotice(ctx, tx, "node_hot_topic", topic.nodeID, topic.id); err != nil {
				return err
			}
		}
		if form.legacyLottery {
			// Fixed lottery replies incur the normal reply cost without earning content rewards.
			pointSettings.DailyTotal = 0
		}
		if err := points.ApplyPost(ctx, tx, pointSettings, topic.id, postID, actorID, topic.authorID, true); err != nil {
			return err
		}
		if err := saveContentUploads(ctx, tx, form.uploads, uploadOwner, postID, reviewID, form.Body, form.Markdown, false); err != nil {
			return err
		}
		if form.aiJob == 0 && form.purchase == nil {
			result.packet, err = postenhance.OnReply(ctx, tx, topic.id, actorID, postID)
			if err != nil {
				return err
			}
		}
		if result.packet == postenhance.PacketReplyClaimed {
			if err := recordForumEvent(ctx, tx, "redpacket_claimed", topic.nodeID, topic.id, postID, actorID); err != nil {
				return err
			}
		}
		if form.purchase != nil {
			err := recordForumEvent(ctx, tx, "post_created", topic.nodeID, topic.id, postID, actorID)
			if err != nil || !form.lotterySettings.LotteryReplyNotify {
				return err
			}
		} else {
			if err := recordPublishedContent(ctx, tx, "post_created", topic.nodeID, topic.id, postID, actorID, form.aiJob, form.Body, form.Markdown); err != nil {
				return err
			}
			if err := notifyMentions(ctx, tx, postID, actorID, form.Body, form.Markdown, nil); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO reply_notifications (post_id, recipient_id)
			SELECT $1, recipient FROM (
			    SELECT $2::bigint AS recipient
			    UNION ALL SELECT $3::bigint WHERE $3::bigint > 0
			    UNION ALL SELECT user_id FROM topic_notification_preferences WHERE topic_id = $5 AND level = 'watching'
			) recipients JOIN users u ON u.id = recipient AND u.account_closed_at IS NULL
			WHERE recipient <> $4 AND NOT EXISTS (SELECT 1 FROM topic_notification_preferences
			    WHERE user_id = recipient AND topic_id = $5 AND level = 'muted')
			ON CONFLICT DO NOTHING
		`, postID, topic.authorID, targetAuthor, actorID, topic.id)
		return err
	}()
	if job.Status == "draft" {
		if errors.Is(err, errContentQueued) {
			if saveErr := aiagents.SetResult(ctx, tx, job, "review", "待内容审核", 0, 0, nil); saveErr != nil {
				return result, saveErr
			}
		} else if err == nil {
			err = aiagents.SetResult(ctx, tx, job, "published", "", result.postID, topicID, nil)
		}
	}
	return result, err
}
