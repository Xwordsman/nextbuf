package aiagents

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed templates/*.html
var Templates embed.FS

type Settings struct {
	Enabled          bool    `json:"enabled"`
	Direct           bool    `json:"direct"`
	Warm             bool    `json:"warm"`
	AutoPublish      bool    `json:"auto_publish"`
	Daily            int     `json:"limit"`
	WarmHours        int     `json:"warm_hours"`
	Model            string  `json:"model"`
	APIURL           *string `json:"api_url,omitempty"`
	ReplyOperatorIDs []int64 `json:"reply_operator_ids,omitempty"`
}

type Account struct {
	ID                    int64
	LegacyUID             *int64
	Username, Name, Style string
	Specialties           []string
	ReplyLimit            int
	NodeIDs               []int64
	Enabled               bool
}

type Job struct {
	ID, AgentID, TopicID, NodeID, TriggerPostID, PublishedPostID, PublishedTopicID int64
	Target, Revision, Attempts                                                     int
	Kind, Status, Title, Body, Brief, Note, AgentName                              string
	RunAt, UpdatedAt                                                               time.Time
	Generation                                                                     Report
	Fingerprint                                                                    []byte
	OperatorID                                                                     int64
	Frontend                                                                       bool
	AgentUsername                                                                  string
}

type Node struct {
	ID         int64
	Slug, Name string
}

func (a Account) UsesNode(id int64) bool { return slices.Contains(a.NodeIDs, id) }

type AdminView struct {
	Settings                Settings
	Accounts                []Account
	Nodes                   []Node
	Jobs                    []Job
	Account                 Account
	Job                     Job
	Preview                 template.HTML
	Notice, Error           string
	ScheduleAt              string
	ModelReady, HasAPIKey   bool
	Tab, Filter, RequestKey string
	Next                    int64
	Search                  string
	ReplyOperators          string
	Total, Active, Mapped   int
	Discussion              Discussion
	Test                    *Result
}

func (a Account) StyleLabel() string {
	switch a.Style {
	case "steps":
		return "分步排查"
	case "reference":
		return "资料补充"
	default:
		return "简明解答"
	}
}

func (a Account) Keywords() string { return strings.Join(a.Specialties, "、") }

func (v *AdminView) FilterAccounts() {
	accounts := v.Accounts
	v.Total = len(accounts)
	v.Accounts = nil
	query := strings.ToLower(v.Search)
	for _, a := range accounts {
		if a.Enabled {
			v.Active++
		}
		text := fmt.Sprintf("%d @%s %s %s", a.ID, a.Username, a.Name, a.Keywords())
		if a.LegacyUID != nil {
			v.Mapped++
			text += fmt.Sprintf(" %d", *a.LegacyUID)
		}
		if !strings.Contains(strings.ToLower(text), query) {
			continue
		}
		switch v.Filter {
		case "active":
			if !a.Enabled {
				continue
			}
		case "inactive":
			if a.Enabled {
				continue
			}
		case "legacy":
			if a.LegacyUID == nil {
				continue
			}
		case "unassigned":
			if len(a.Specialties) > 0 && len(a.NodeIDs) > 0 {
				continue
			}
		}
		v.Accounts = append(v.Accounts, a)
	}
}

func (j Job) StatusLabel() string {
	if j.Suggestion() {
		return "待确认"
	}
	return map[string]string{"draft": "草稿", "queued": "待发表", "running": "处理中", "review": "待审核", "published": "已发表", "skipped": "已跳过", "failed": "失败", "cancelled": "已取消"}[j.Status]
}

func (j Job) KindLabel() string {
	if j.Frontend {
		if j.TopicID == 0 {
			return "前台手动发帖"
		}
		return "前台手动回复"
	}
	return map[string]string{"manual": "手动撰写", "direct": "定向提问", "warm": "无人解答"}[j.Kind]
}

func (j Job) Suggestion() bool { return j.Kind != "manual" && j.Status == "draft" }

func (j Job) CanCancel() bool {
	return j.Status == "draft" || j.Status == "queued" || j.Status == "running"
}

func Nodes(ctx context.Context, pool *pgxpool.Pool) ([]Node, error) {
	rows, err := pool.Query(ctx, `SELECT id,slug,name FROM nodes WHERE is_public ORDER BY name,id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Node])
}

var (
	ErrDisabled = errors.New("请先在插件管理中启用 AI 虚拟会员。")
	ErrAccount  = errors.New("虚拟会员账号不可用，或用户名、旧 UID 已被使用。")
	ErrJob      = errors.New("任务已更新或当前状态不允许此操作，请刷新后重试。")
	ErrTarget   = errors.New("请选择公开节点，或填写可回复的公开主题及楼层。")
)

func SaveSettings(ctx context.Context, pool *pgxpool.Pool, s Settings, apiKey string, clearKey bool) error {
	address := s.APIAddress()
	legacyKey := ""
	if apiKey == "" && !clearKey && address != "" && address == legacyEndpoint() {
		legacyKey = legacyAPIKey()
	}
	result, err := pool.Exec(ctx, `UPDATE site_settings SET
		ai_agents_settings = ai_agents_settings || jsonb_build_object('direct',$1::boolean,'warm',$2::boolean,
			'limit',$3::integer,'warm_hours',$4::integer,'model',$5::text,'api_url',$6::text,'auto_publish',$10::boolean,
			'reply_operator_ids',COALESCE($11::bigint[], '{}')),
		ai_agents_api_key = CASE
			WHEN $8::boolean OR $6 = '' THEN ''
			WHEN $7::text <> '' THEN $7
			WHEN ai_agents_settings->>'api_url' = $6 THEN ai_agents_api_key
			WHEN NOT (ai_agents_settings ? 'api_url') THEN $9::text
			ELSE '' END
		WHERE singleton AND NOT EXISTS (
			SELECT FROM unnest($11::bigint[]) AS op(id) LEFT JOIN users u ON u.id=op.id
			WHERE u.id IS NULL OR u.is_bot OR u.account_closed_at IS NOT NULL
		)`, s.Direct, s.Warm, s.Daily, s.WarmHours, s.Model, address, apiKey, clearKey, legacyKey, s.AutoPublish, s.ReplyOperatorIDs)
	if err == nil && result.RowsAffected() == 0 {
		return ErrReplyOperators
	}
	return err
}

const accountColumns = `a.user_id, a.legacy_uid, u.username, u.display_name, a.reply_style, a.specialties, a.reply_limit, a.node_ids, a.enabled`

func Accounts(ctx context.Context, pool *pgxpool.Pool) ([]Account, error) {
	rows, err := pool.Query(ctx, `SELECT `+accountColumns+`
		FROM ai_agent_accounts a JOIN users u ON u.id=a.user_id ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Account])
}

func GetAccount(ctx context.Context, tx pgx.Tx, id int64) (Account, error) {
	var a Account
	err := tx.QueryRow(ctx, `SELECT `+accountColumns+` FROM ai_agent_accounts a JOIN users u ON u.id=a.user_id
		WHERE a.user_id=$1 AND a.enabled AND u.is_bot AND u.account_closed_at IS NULL
		AND (u.silenced_until>now() OR u.suspended_until>now()) IS NOT TRUE FOR SHARE OF a`, id).
		Scan(&a.ID, &a.LegacyUID, &a.Username, &a.Name, &a.Style, &a.Specialties, &a.ReplyLimit, &a.NodeIDs, &a.Enabled)
	return a, err
}

func SaveAccount(ctx context.Context, pool *pgxpool.Pool, account Account) (int64, error) {
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := validateNodes(ctx, tx, account.NodeIDs); err != nil {
			return err
		}
		if account.ID == 0 {
			if err := tx.QueryRow(ctx, `INSERT INTO users (username, display_name, is_bot, trust_level)
				SELECT $1, $2, true, COALESCE((registration_settings->>'initial_trust')::smallint, 0)
				FROM site_settings WHERE singleton ON CONFLICT (username) DO NOTHING RETURNING id`, account.Username, account.Name).Scan(&account.ID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO ai_agent_accounts (user_id, legacy_uid, specialties, node_ids, enabled, reply_style, reply_limit) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
				account.ID, account.LegacyUID, account.Specialties, account.NodeIDs, account.Enabled, account.Style, account.ReplyLimit)
			return err
		}
		result, err := tx.Exec(ctx, `UPDATE ai_agent_accounts SET legacy_uid=COALESCE(legacy_uid,$2), specialties=$3, node_ids=$4, enabled=$5,
			reply_style=$6, reply_limit=$7 WHERE user_id=$1 AND EXISTS (SELECT 1 FROM users WHERE id=$1 AND is_bot AND account_closed_at IS NULL)`,
			account.ID, account.LegacyUID, account.Specialties, account.NodeIDs, account.Enabled, account.Style, account.ReplyLimit)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return ErrAccount
		}
		_, err = tx.Exec(ctx, `UPDATE users SET display_name=$2 WHERE id=$1 AND is_bot`, account.ID, account.Name)
		return err
	})
	return account.ID, err
}

func validateNodes(ctx context.Context, tx pgx.Tx, ids []int64) error {
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM nodes WHERE is_public AND id=ANY($1)`, ids).Scan(&count); err != nil {
		return err
	}
	if count != len(ids) {
		return ErrTarget
	}
	return nil
}

func AssignAccounts(ctx context.Context, pool *pgxpool.Pool, ids, nodes []int64, specialties []string) error {
	if len(ids) == 0 || len(nodes) == 0 || len(specialties) == 0 {
		return ErrAccount
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := validateNodes(ctx, tx, nodes); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `UPDATE ai_agent_accounts a SET node_ids=$2, specialties=$3
			FROM users u WHERE a.user_id=ANY($1) AND u.id=a.user_id AND u.is_bot AND u.account_closed_at IS NULL`, ids, nodes, specialties)
		if err != nil {
			return err
		}
		if result.RowsAffected() != int64(len(ids)) {
			return ErrAccount
		}
		return nil
	})
}

const jobColumns = `j.id,j.agent_id,j.topic_id,j.node_id,j.trigger_post_id,j.published_post_id,j.published_topic_id,j.target_position,j.revision,j.attempts,
	j.kind,j.status,j.title,j.body,j.brief,j.note,u.display_name,j.run_at,j.updated_at,j.generation,j.context_hash,
	COALESCE(j.operator_id,0),(j.request_key LIKE 'front-reply:%' OR j.request_key LIKE 'front-topic:%'),u.username`

func SelectJobs(ctx context.Context, pool *pgxpool.Pool, status string, before int64) ([]Job, error) {
	rows, err := pool.Query(ctx, `SELECT `+jobColumns+` FROM ai_agent_jobs j JOIN users u ON u.id=j.agent_id
		WHERE ($1='' OR (j.status=$1 AND ($1<>'draft' OR j.kind='manual')) OR ($1='suggestion' AND j.status='draft' AND j.kind<>'manual'))
		AND ($2::bigint=0 OR j.id<$2) ORDER BY j.id DESC LIMIT 31`, status, before)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Job])
}

func GetJob(ctx context.Context, pool *pgxpool.Pool, id int64) (Job, error) {
	rows, err := pool.Query(ctx, `SELECT `+jobColumns+` FROM ai_agent_jobs j JOIN users u ON u.id=j.agent_id WHERE j.id=$1`, id)
	if err != nil {
		return Job{}, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToStructByPos[Job])
}

func Submission(id int64) string { return fmt.Sprintf("ai-agent-%d", id) }

func SaveDraft(ctx context.Context, tx pgx.Tx, j Job, operator int64, requestKey string) (int64, bool, error) {
	if j.ID == 0 {
		err := tx.QueryRow(ctx, `INSERT INTO ai_agent_jobs
			(agent_id,operator_id,kind,status,request_key,topic_id,target_position,node_id,title,body,brief)
			VALUES ($1,$2,'manual','draft',$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (request_key) DO NOTHING
			RETURNING id`, j.AgentID, operator, requestKey, j.TopicID, j.Target, j.NodeID, j.Title, j.Body, j.Brief).Scan(&j.ID)
		if !errors.Is(err, pgx.ErrNoRows) {
			return j.ID, err == nil, err
		}
		err = tx.QueryRow(ctx, `SELECT id FROM ai_agent_jobs WHERE request_key=$1 AND operator_id=$2`, requestKey, operator).Scan(&j.ID)
		return j.ID, false, err
	}
	err := tx.QueryRow(ctx, `UPDATE ai_agent_jobs SET agent_id=$3, operator_id=$4, topic_id=$5,target_position=$6,node_id=$7,
		title=$8,body=$9,brief=$10,revision=revision+1,updated_at=now()
		WHERE id=$1 AND revision=$2 AND kind='manual' AND status='draft' RETURNING id`,
		j.ID, j.Revision, j.AgentID, operator, j.TopicID, j.Target, j.NodeID, j.Title, j.Body, j.Brief).Scan(&j.ID)
	return j.ID, err == nil, err
}

func Queue(ctx context.Context, tx pgx.Tx, id int64, revision int, runAt *time.Time) error {
	result, err := tx.Exec(ctx, `UPDATE ai_agent_jobs SET status='queued', run_at=COALESCE($3,now()), revision=revision+1,updated_at=now()
		WHERE id=$1 AND revision=$2 AND status='draft' AND kind='manual'`, id, revision, runAt)
	if err == nil && result.RowsAffected() == 0 {
		return ErrJob
	}
	return err
}

func Cancel(ctx context.Context, pool *pgxpool.Pool, id int64) error {
	result, err := pool.Exec(ctx, `UPDATE ai_agent_jobs SET status='cancelled', note='管理员取消', lease_until=NULL, updated_at=now()
		WHERE id=$1 AND status IN ('draft','queued','running')`, id)
	if err == nil && result.RowsAffected() == 0 {
		return ErrJob
	}
	return err
}

func Approve(ctx context.Context, pool *pgxpool.Pool, id int64, revision int, actor int64) error {
	result, err := pool.Exec(ctx, `UPDATE ai_agent_jobs SET status='queued', revision=revision+1, attempts=0, run_at=now(), updated_at=now(),
		generation=jsonb_set(generation,'{approved_by}',to_jsonb($3::bigint)), note='已确认，等待复核上下文'
		WHERE id=$1 AND revision=$2 AND kind<>'manual' AND status='draft' AND body<>'' AND context_hash IS NOT NULL
		AND EXISTS (SELECT FROM site_settings WHERE singleton AND site_open AND ai_agents_settings @> '{"enabled":true}')`, id, revision, actor)
	if err == nil && result.RowsAffected() == 0 {
		return ErrJob
	}
	return err
}
