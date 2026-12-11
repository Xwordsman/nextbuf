package aiagents

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed templates/*.html
var Templates embed.FS

type Settings struct {
	Enabled   bool    `json:"enabled"`
	Direct    bool    `json:"direct"`
	Warm      bool    `json:"warm"`
	Daily     int     `json:"limit"`
	WarmHours int     `json:"warm_hours"`
	Model     string  `json:"model"`
	APIURL    *string `json:"api_url,omitempty"`
}

type Account struct {
	ID                      int64
	LegacyUID               *int64
	Username, Name, Persona string
	NodeIDs                 []int64
	Enabled                 bool
}

type Job struct {
	ID, AgentID, TopicID, NodeID, TriggerPostID, PublishedPostID, PublishedTopicID int64
	Target, Revision, Attempts                                                     int
	Kind, Status, Title, Body, Brief, Note, AgentName                              string
	RunAt, UpdatedAt                                                               time.Time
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
}

func (j Job) StatusLabel() string {
	return map[string]string{"draft": "草稿", "queued": "待发表", "running": "处理中", "review": "待审核", "published": "已发表", "skipped": "已跳过", "failed": "失败", "cancelled": "已取消"}[j.Status]
}

func (j Job) KindLabel() string {
	return map[string]string{"manual": "代发", "direct": "定向回复", "warm": "暖场"}[j.Kind]
}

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
	_, err := pool.Exec(ctx, `UPDATE site_settings SET
		ai_agents_settings = ai_agents_settings || jsonb_build_object('direct',$1::boolean,'warm',$2::boolean,
			'limit',$3::integer,'warm_hours',$4::integer,'model',$5::text,'api_url',$6::text),
		ai_agents_api_key = CASE
			WHEN $8::boolean OR $6 = '' THEN ''
			WHEN $7::text <> '' THEN $7
			WHEN ai_agents_settings->>'api_url' = $6 THEN ai_agents_api_key
			WHEN NOT (ai_agents_settings ? 'api_url') THEN $9::text
			ELSE '' END
		WHERE singleton`, s.Direct, s.Warm, s.Daily, s.WarmHours, s.Model, address, apiKey, clearKey, legacyKey)
	return err
}

const accountColumns = `a.user_id, a.legacy_uid, u.username, u.display_name, a.persona, a.node_ids, a.enabled`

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
		WHERE a.user_id=$1 AND a.enabled AND u.is_bot AND u.account_closed_at IS NULL FOR SHARE OF a`, id).
		Scan(&a.ID, &a.LegacyUID, &a.Username, &a.Name, &a.Persona, &a.NodeIDs, &a.Enabled)
	return a, err
}

func SaveAccount(ctx context.Context, pool *pgxpool.Pool, account Account) (int64, error) {
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if account.ID == 0 {
			if err := tx.QueryRow(ctx, `INSERT INTO users (username, display_name, is_bot, show_profile_level)
				VALUES ($1,$2,true,false) ON CONFLICT (username) DO NOTHING RETURNING id`, account.Username, account.Name).Scan(&account.ID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO ai_agent_accounts (user_id, legacy_uid, persona, node_ids, enabled) VALUES ($1,$2,$3,$4,$5)`,
				account.ID, account.LegacyUID, account.Persona, account.NodeIDs, account.Enabled)
			return err
		}
		result, err := tx.Exec(ctx, `UPDATE ai_agent_accounts SET legacy_uid=$2, persona=$3, node_ids=$4, enabled=$5 WHERE user_id=$1`,
			account.ID, account.LegacyUID, account.Persona, account.NodeIDs, account.Enabled)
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

const jobColumns = `j.id,j.agent_id,j.topic_id,j.node_id,j.trigger_post_id,j.published_post_id,j.published_topic_id,j.target_position,j.revision,j.attempts,
	j.kind,j.status,j.title,j.body,j.brief,j.note,u.display_name,j.run_at,j.updated_at`

func SelectJobs(ctx context.Context, pool *pgxpool.Pool, status string, before int64) ([]Job, error) {
	rows, err := pool.Query(ctx, `SELECT `+jobColumns+` FROM ai_agent_jobs j JOIN users u ON u.id=j.agent_id
		WHERE ($1='' OR j.status=$1) AND ($2::bigint=0 OR j.id<$2) ORDER BY j.id DESC LIMIT 31`, status, before)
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
