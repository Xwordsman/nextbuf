package aiagents

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/blackhouse"
)

// Enqueue runs with the post insert. The plugin flags are checked before looking up eligible accounts.
func Enqueue(ctx context.Context, tx pgx.Tx, postID int64, first bool, names []string) error {
	_, err := tx.Exec(ctx, `WITH config AS MATERIALIZED (
		SELECT ai_agents_settings AS s FROM site_settings WHERE singleton AND site_open
		AND ai_agents_settings @> '{"enabled":true}' AND ai_agents_settings->>'model' <> ''
		AND (ai_agents_settings @> '{"direct":true}' OR ($2 AND ai_agents_settings @> '{"warm":true}'))
	), target AS MATERIALIZED (
		SELECT p.id,p.author_id,p.topic_id,p.position,t.node_id, parent.author_id AS parent_author,config.s,
			lower(concat_ws(' ',t.title,array_to_string(t.tags,' '),`+topics.PublicPostBody+`)) AS search_text
		FROM config CROSS JOIN posts p JOIN topics t ON t.id=p.topic_id JOIN nodes n ON n.id=t.node_id
		JOIN users u ON u.id=p.author_id LEFT JOIN posts parent ON parent.topic_id=t.id AND parent.position=p.reply_to_position
		WHERE p.id=$1 AND `+topics.PublicFilter+` AND NOT t.is_locked AND NOT u.is_bot
		AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL
		AND NOT `+blackhouse.RestrictedContent+` AND length(btrim(`+topics.PublicPostBody+`))>0
	), candidates AS (
		SELECT a.user_id,target.*,matches.score,
			CASE WHEN s @> '{"direct":true}' AND (bot.username=ANY($3::text[]) OR a.user_id=parent_author)
				THEN 'direct' ELSE 'warm' END AS kind
		FROM target JOIN ai_agent_accounts a ON a.enabled AND (cardinality(a.node_ids)=0 OR target.node_id=ANY(a.node_ids))
		JOIN users bot ON bot.id=a.user_id AND bot.is_bot AND bot.account_closed_at IS NULL
			AND (bot.silenced_until>now() OR bot.suspended_until>now()) IS NOT TRUE
		CROSS JOIN LATERAL (SELECT count(*) AS score FROM unnest(a.specialties) AS keyword
			WHERE strpos(target.search_text,lower(keyword))>0) matches
		WHERE (s @> '{"direct":true}' AND (bot.username=ANY($3::text[]) OR a.user_id=parent_author))
			OR ($2 AND s @> '{"warm":true}' AND target.node_id=ANY(a.node_ids) AND matches.score>0)
	), chosen AS (
		SELECT * FROM candidates ORDER BY kind,user_id IS DISTINCT FROM parent_author,score DESC,
			md5(user_id::text || ':' || id::text) LIMIT 1
	)
	INSERT INTO ai_agent_jobs (agent_id,kind,status,request_key,topic_id,target_position,trigger_post_id,run_at)
	SELECT user_id,kind,'queued',kind || ':' || id,topic_id,CASE kind WHEN 'direct' THEN position ELSE 0 END,id,
		now()+CASE kind WHEN 'direct' THEN interval '2 minutes' ELSE make_interval(hours=>(s->>'warm_hours')::integer) END
	FROM chosen ON CONFLICT (request_key) DO NOTHING`, postID, first, names)
	return err
}

func Claim(ctx context.Context, pool *pgxpool.Pool) (Job, error) {
	_, err := pool.Exec(ctx, `WITH expired AS (
		UPDATE ai_agent_jobs j SET status='skipped',note='触发内容已超过 48 小时。',updated_at=now()
		FROM posts p WHERE j.status='draft' AND j.kind<>'manual' AND p.id=j.trigger_post_id
		AND p.created_at<=now()-interval '48 hours'
	) UPDATE ai_agent_jobs SET status=CASE WHEN attempts>=3 THEN 'failed' ELSE 'queued' END,
		note='任务超时，已结束本次尝试',lease_until=NULL,updated_at=now()
		WHERE status='running' AND lease_until<=now()`)
	if err != nil {
		return Job{}, err
	}
	rows, err := pool.Query(ctx, `WITH next AS (
		SELECT j.id FROM ai_agent_jobs j CROSS JOIN site_settings s WHERE s.singleton AND s.site_open
		AND s.ai_agents_settings @> '{"enabled":true}' AND j.status='queued' AND j.run_at<=now()
		AND (j.kind='manual' OR j.context_hash IS NOT NULL OR (s.ai_agents_settings->>'model' <> ''
			AND COALESCE(s.ai_agents_settings->>'api_url' <> '', $1::boolean)))
		ORDER BY CASE j.kind WHEN 'direct' THEN 0 WHEN 'manual' THEN 1 ELSE 2 END,j.run_at,j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED
	), claimed AS (
		UPDATE ai_agent_jobs j SET status='running', attempts=attempts+1, lease_until=now()+interval '2 minutes', updated_at=now()
		FROM next WHERE next.id=j.id RETURNING j.*
	) SELECT `+jobColumns+` FROM claimed j JOIN users u ON u.id=j.agent_id`, legacyEndpoint() != "")
	if err != nil {
		return Job{}, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToStructByPos[Job])
}

func LockClaim(ctx context.Context, tx pgx.Tx, job Job) error {
	var id int64
	return tx.QueryRow(ctx, `SELECT id FROM ai_agent_jobs WHERE id=$1 AND status='running' AND attempts=$2
		AND revision=$3 AND lease_until>now() FOR UPDATE`, job.ID, job.Attempts, job.Revision).Scan(&id)
}

func SetResult(ctx context.Context, tx pgx.Tx, job Job, status, note string, postID, topicID int64, fingerprint []byte) error {
	_, err := tx.Exec(ctx, `UPDATE ai_agent_jobs SET status=$2,note=$3,published_post_id=$4,
		published_topic_id=$5,lease_until=NULL,updated_at=now(),
		published_at=CASE WHEN $2='published' THEN now() ELSE NULL END,
		title=$6,body=$7,context_hash=$8,generation=$9 WHERE id=$1`, job.ID, status, note, postID, topicID, job.Title, job.Body, fingerprint, job.Generation)
	return err
}

func ReviewJob(ctx context.Context, tx pgx.Tx, id int64, submission string, author int64) (Job, []byte, error) {
	rows, err := tx.Query(ctx, `SELECT `+jobColumns+` FROM ai_agent_jobs j JOIN users u ON u.id=j.agent_id
		WHERE j.id=$1 AND j.agent_id=$2 AND j.status='review' FOR UPDATE OF j`, id, author)
	if err != nil {
		return Job{}, nil, err
	}
	job, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[Job])
	if err == nil && submission != Submission(job.ID) {
		err = ErrJob
	}
	return job, job.Fingerprint, err
}

func FailAttempt(ctx context.Context, pool *pgxpool.Pool, job Job, status, note string, retry bool) error {
	var delay time.Duration
	if retry && job.Attempts < 3 {
		status, delay = "queued", time.Duration(job.Attempts)*time.Minute
	}
	_, err := pool.Exec(ctx, `UPDATE ai_agent_jobs SET status=$3,note=$4,lease_until=NULL,updated_at=now(),generation=$6,
		run_at=CASE WHEN $3='queued' THEN now()+make_interval(secs=>$5) ELSE run_at END
		WHERE id=$1 AND attempts=$2 AND status='running' AND revision=$7`, job.ID, job.Attempts, status, note, delay.Seconds(), job.Generation, job.Revision)
	return err
}

func CancelTopicJobs(ctx context.Context, tx pgx.Tx, topic int64) error {
	_, err := tx.Exec(ctx, `UPDATE ai_agent_jobs SET status='cancelled',note='主题已彻底删除',lease_until=NULL,updated_at=now()
		WHERE topic_id=$1 AND status IN ('draft','queued','running','review')`, topic)
	return err
}
