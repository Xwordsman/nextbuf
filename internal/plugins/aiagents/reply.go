package aiagents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrReplyOperators = errors.New("请填写有效的会员 UID，多个 UID 用逗号分隔。虚拟会员和已注销的账号无法获得授权。")

func (s Settings) CanReplyAs(id int64) bool {
	return s.Enabled && id > 0 && slices.Contains(s.ReplyOperatorIDs, id)
}

func (s Settings) ReplyOperators() string {
	ids := make([]string, len(s.ReplyOperatorIDs))
	for i, id := range s.ReplyOperatorIDs {
		ids[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(ids, ", ")
}

func ParseReplyOperators(value string) ([]int64, error) {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || unicode.IsSpace(r)
	})
	ids := make([]int64, 0, len(fields))
	seen := make(map[int64]bool)
	for _, field := range fields {
		value, err := strconv.ParseUint(field, 10, 63)
		if err != nil || value == 0 {
			return nil, ErrReplyOperators
		}
		id := int64(value)
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

type ReplyChoice struct {
	ID             int64
	Name, Username string
	NodeSlugs      string
}

const availableAccounts = `
	FROM ai_agent_accounts a JOIN users u ON u.id=a.user_id
	WHERE a.enabled AND u.is_bot AND u.account_closed_at IS NULL
	AND (u.silenced_until>now() OR u.suspended_until>now()) IS NOT TRUE
	AND ($1::bigint=0 OR cardinality(a.node_ids)=0 OR $1=ANY(a.node_ids))`

func ReplyChoices(ctx context.Context, pool *pgxpool.Pool, nodeID int64) ([]ReplyChoice, error) {
	// The new-topic composer can change nodes without reloading the form.
	rows, err := pool.Query(ctx, `SELECT u.id, u.display_name, u.username,
		CASE WHEN $1::bigint=0 AND cardinality(a.node_ids)>0 THEN
			COALESCE((SELECT string_agg(n.slug,' ') FROM nodes n WHERE n.id=ANY(a.node_ids) AND n.is_public), '-')
		ELSE '' END`+availableAccounts+` ORDER BY u.username`, nodeID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ReplyChoice])
}

func ChooseReplyAccount(ctx context.Context, tx pgx.Tx, nodeID int64, choice string) (ReplyChoice, error) {
	var account ReplyChoice
	var id int64
	if choice != "random" {
		var err error
		id, err = strconv.ParseInt(choice, 10, 64)
		if err != nil || id <= 0 || choice != strconv.FormatInt(id, 10) {
			return account, ErrAccount
		}
	}
	err := tx.QueryRow(ctx, `SELECT u.id, u.display_name, u.username`+availableAccounts+` AND ($2::bigint=0 OR a.user_id=$2)
		ORDER BY random() LIMIT 1 FOR SHARE OF a`, nodeID, id).Scan(&account.ID, &account.Name, &account.Username)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrAccount
	}
	return account, err
}

// The caller holds the topic lock. Recover the original choice before drawing again on a retry.
func StartReply(ctx context.Context, tx pgx.Tx, job Job, nodeID int64, choice, submission string) (Job, error) {
	key := fmt.Sprintf("front-reply:%d:%d:%s", job.OperatorID, job.TopicID, submission)
	var prior Job
	err := tx.QueryRow(ctx, `SELECT j.id,j.agent_id,j.status,j.published_post_id,u.display_name,u.username FROM ai_agent_jobs j
		JOIN users u ON u.id=j.agent_id WHERE j.request_key=$1 AND j.operator_id=$2`, key, job.OperatorID).
		Scan(&prior.ID, &prior.AgentID, &prior.Status, &prior.PublishedPostID, &prior.AgentName, &prior.AgentUsername)
	if !errors.Is(err, pgx.ErrNoRows) {
		return prior, err
	}
	return startFrontendJob(ctx, tx, job, nodeID, choice, key)
}

func TopicRequestKey(operator int64, submission string) string {
	return fmt.Sprintf("front-topic:%d:%s", operator, submission)
}

// The composer lock serializes publishes and checks for a completed request first.
func StartTopic(ctx context.Context, tx pgx.Tx, job Job, choice, submission string) (Job, error) {
	return startFrontendJob(ctx, tx, job, job.NodeID, choice, TopicRequestKey(job.OperatorID, submission))
}

func startFrontendJob(ctx context.Context, tx pgx.Tx, job Job, nodeID int64, choice, key string) (Job, error) {
	account, err := ChooseReplyAccount(ctx, tx, nodeID, choice)
	if err != nil {
		return job, err
	}
	job.AgentID, job.AgentName, job.AgentUsername = account.ID, account.Name, account.Username
	job.Status = "draft"
	job.Brief = "指定账号"
	if choice == "random" {
		job.Brief = "随机账号"
	}
	var created bool
	job.ID, created, err = SaveDraft(ctx, tx, job, job.OperatorID, key)
	if err == nil && !created {
		return job, ErrJob
	}
	return job, err
}
