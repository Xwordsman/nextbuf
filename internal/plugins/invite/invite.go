package invite

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/points"
)

const (
	Path     = "/invites"
	Off      = "off"
	Optional = "optional"
	Required = "required"
	PageSize = 20
)

//go:embed templates/*.html
var Templates embed.FS

var (
	ErrDisabled = errors.New("用户邀请已关闭。")
	ErrRequired = errors.New("请输入邀请码。")
	ErrInvalid  = errors.New("此邀请码无效、已过期、已使用或已作废。")
	ErrMember   = errors.New("当前账号无法生成邀请码。")
	ErrTrust    = errors.New("达到设定的信任等级后才能生成邀请码。")
	ErrLimit    = errors.New("有效邀请码已达到上限。")
	ErrRequest  = errors.New("请刷新页面后再生成邀请码。")
	codePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	requestKey  = regexp.MustCompile(`^[A-Z2-7]{26}$`)
)

type Settings struct {
	PluginEnabled   bool   `json:"enabled"`
	Mode            string `json:"mode"`
	MinTrust        int    `json:"min_trust"`
	Days            int    `json:"days"`
	ActiveLimit     int    `json:"active_limit"`
	Cost            int64  `json:"cost"`
	InviterReward   int64  `json:"inviter_reward"`
	NewMemberReward int64  `json:"new_member_reward"`
}

func (s Settings) RegistrationMode() string {
	if s.PluginEnabled && (s.Mode == Optional || s.Mode == Required) {
		return s.Mode
	}
	return Off
}

func (s Settings) Active() bool { return s.RegistrationMode() != Off }

func ParseSettings(form url.Values) (Settings, error) {
	s := Settings{Mode: form.Get("mode")}
	if s.Mode != Off && s.Mode != Optional && s.Mode != Required {
		return s, errors.New("请选择有效的注册邀请模式。")
	}
	for _, field := range []struct {
		key, label string
		dest       *int64
	}{
		{"cost", "购买费用", &s.Cost},
		{"inviter_reward", "邀请人奖励", &s.InviterReward},
		{"new_member_reward", "受邀会员奖励", &s.NewMemberReward},
	} {
		value, err := strconv.ParseUint(form.Get(field.key), 10, 31)
		if err != nil {
			return s, errors.New(field.label + "须为 0 至 2147483647 之间的整数。")
		}
		*field.dest = int64(value)
	}
	for _, field := range []struct {
		key, label string
		max        int
		dest       *int
	}{
		{"min_trust", "最低信任等级", 4, &s.MinTrust},
		{"days", "有效期", 3650, &s.Days},
		{"active_limit", "有效码上限", 1000, &s.ActiveLimit},
	} {
		value, err := strconv.Atoi(form.Get(field.key))
		if err != nil || value < 0 || value > field.max {
			return s, errors.New(field.label + "须为 0 至 " + strconv.Itoa(field.max) + " 之间的整数。")
		}
		*field.dest = value
	}
	return s, nil
}

func Save(ctx context.Context, pool *pgxpool.Pool, settings Settings) error {
	_, err := pool.Exec(ctx, `UPDATE site_settings SET invite_settings = invite_settings || ($1::jsonb - 'enabled') WHERE singleton`, settings)
	return err
}

const active = `used_at IS NULL AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > statement_timestamp())`

func Issue(ctx context.Context, pool *pgxpool.Pool, actorID int64, system bool, key string) error {
	if !requestKey.MatchString(key) {
		return ErrRequest
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var settings Settings
		var open, pointsEnabled bool
		err := tx.QueryRow(ctx, `SELECT invite_settings, site_open, point_settings @> '{"enabled":true}'
			FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&settings, &open, &pointsEnabled)
		if err != nil {
			return err
		}
		if !settings.Active() || !open && !system {
			return ErrDisabled
		}
		var priorIssuer *int64
		err = tx.QueryRow(ctx, `SELECT issued_by FROM user_invites WHERE request_key = $1`, key).Scan(&priorIssuer)
		if err == nil {
			if priorIssuer != nil && *priorIssuer == actorID {
				return nil
			}
			return ErrRequest
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var inviter *int64
		source, cost := "system", int64(0)
		if !system {
			if err := checkIssuer(ctx, tx, settings, actorID); err != nil {
				return err
			}
			inviter, source = &actorID, "member"
			if pointsEnabled {
				cost = settings.Cost
			}
		}
		var id int64
		activeDays := time.Duration(settings.Days) * 24 * time.Hour
		var expires *time.Time
		if activeDays > 0 {
			expiry := time.Now().Add(activeDays)
			expires = &expiry
		}
		if err := tx.QueryRow(ctx, `INSERT INTO user_invites (code, inviter_id, issued_by, source, request_key, expires_at, cost)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`, rand.Text(), inviter, actorID, source, key, expires, cost).Scan(&id); err != nil {
			return err
		}
		if err := points.ChargeInvite(ctx, tx, actorID, id, cost); err != nil {
			return err
		}
		return recordEvent(ctx, tx, "invite_issued", actorID)
	})
}

func checkIssuer(ctx context.Context, tx pgx.Tx, s Settings, actorID int64) error {
	var trust int
	var eligible bool
	err := tx.QueryRow(ctx, `SELECT trust_level, GREATEST(silenced_until, suspended_until) <= statement_timestamp()
		OR (silenced_until IS NULL AND suspended_until IS NULL) FROM users WHERE id = $1 AND NOT is_bot FOR NO KEY UPDATE`, actorID).Scan(&trust, &eligible)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !eligible {
		return ErrMember
	}
	if err != nil {
		return err
	}
	if trust < s.MinTrust {
		return ErrTrust
	}
	var count int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_invites WHERE inviter_id = $1 AND `+active, actorID).Scan(&count); err != nil {
		return err
	}
	if count >= int64(s.ActiveLimit) {
		return ErrLimit
	}
	return nil
}

type Batch struct {
	Count, Days int
	Reward      int64
}

func ParseBatch(form url.Values) (Batch, error) {
	count, countErr := strconv.Atoi(form.Get("batch_count"))
	days, daysErr := strconv.Atoi(form.Get("batch_days"))
	reward, rewardErr := strconv.ParseUint(form.Get("batch_invitee_reward"), 10, 31)
	if countErr != nil || count < 1 || count > 100 || daysErr != nil || days < 0 || days > 3650 || rewardErr != nil {
		return Batch{}, errors.New("请填写 1 至 100 个邀请码、0 至 3650 天有效期及非负的受邀会员奖励。")
	}
	return Batch{Count: count, Days: days, Reward: int64(reward)}, nil
}

func IssueBatch(ctx context.Context, pool *pgxpool.Pool, actorID int64, key string, batch Batch) error {
	if !requestKey.MatchString(key) || batch.Count < 1 || batch.Count > 100 || batch.Days < 0 || batch.Days > 3650 || batch.Reward < 0 {
		return ErrRequest
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var settings Settings
		if err := tx.QueryRow(ctx, `SELECT invite_settings FROM site_settings WHERE singleton FOR SHARE`).Scan(&settings); err != nil {
			return err
		}
		if !settings.Active() {
			return ErrDisabled
		}
		result, err := tx.Exec(ctx, `INSERT INTO invite_batches (request_key, issued_by, code_count, valid_days, registration_reward)
			VALUES ($1, $2, $3, $4, $5) ON CONFLICT (request_key) DO NOTHING`, key, actorID, batch.Count, batch.Days, batch.Reward)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			var owner *int64
			var prior Batch
			if err := tx.QueryRow(ctx, `SELECT issued_by, code_count, valid_days, registration_reward FROM invite_batches WHERE request_key = $1`, key).
				Scan(&owner, &prior.Count, &prior.Days, &prior.Reward); err != nil {
				return err
			}
			if owner == nil || *owner != actorID || prior != batch {
				return ErrRequest
			}
			return nil
		}
		codes := make([]string, batch.Count)
		for i := range codes {
			codes[i] = rand.Text()
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_invites (code, issued_by, source, expires_at, registration_reward_override, batch_key)
			SELECT code, $1, 'system', CASE WHEN $2::integer > 0 THEN transaction_timestamp() + make_interval(hours => $2 * 24) END, $3, $4
			FROM unnest($5::text[]) AS codes(code)`, actorID, batch.Days, batch.Reward, key, codes); err != nil {
			return err
		}
		return recordEvent(ctx, tx, "invite_issued", actorID)
	})
}

func Revoke(ctx context.Context, pool *pgxpool.Pool, actorID, id int64, system bool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var settings Settings
		var open bool
		if err := tx.QueryRow(ctx, `SELECT invite_settings, site_open FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&settings, &open); err != nil {
			return err
		}
		if !settings.PluginEnabled || !system && (!settings.Active() || !open) {
			return ErrDisabled
		}
		result, err := tx.Exec(ctx, `UPDATE user_invites SET revoked_at = statement_timestamp()
			WHERE id = $1 AND ($2 OR inviter_id = $3) AND `+active, id, system, actorID)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return ErrInvalid
		}
		return recordEvent(ctx, tx, "invite_revoked", actorID)
	})
}

// ForRegistration runs under the host's registration policy lock. A pending
// email verification identifies the same code by ID and rechecks its validity.
func ForRegistration(ctx context.Context, tx pgx.Tx, code string, pendingID *int64) (*int64, error) {
	var settings Settings
	if err := tx.QueryRow(ctx, `SELECT invite_settings FROM site_settings WHERE singleton`).Scan(&settings); err != nil {
		return nil, err
	}
	if !settings.Active() {
		return nil, nil
	}
	code = strings.TrimSpace(code)
	if code == "" && pendingID == nil {
		if settings.Mode == Required {
			return nil, ErrRequired
		}
		return nil, nil
	}
	if pendingID == nil && !codePattern.MatchString(code) {
		return nil, ErrInvalid
	}
	var id int64
	err := tx.QueryRow(ctx, `SELECT id FROM user_invites WHERE (id = $1 OR code = $2) AND `+active, pendingID, code).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalid
	}
	return &id, err
}

func Redeem(ctx context.Context, tx pgx.Tx, id, memberID int64) error {
	var inviter *int64
	var inviterReward, newMemberReward int64
	err := tx.QueryRow(ctx, `UPDATE user_invites SET used_by = $2, used_at = statement_timestamp(),
		inviter_reward = CASE WHEN inviter_id IS NOT NULL AND point_settings @> '{"enabled":true}'
			THEN (invite_settings->>'inviter_reward')::bigint ELSE 0 END,
		new_member_reward = CASE WHEN point_settings @> '{"enabled":true}'
			THEN COALESCE(registration_reward_override, (invite_settings->>'new_member_reward')::bigint, 0) ELSE 0 END
		FROM site_settings WHERE singleton AND id = $1 AND `+active+`
		RETURNING inviter_id, inviter_reward, new_member_reward`, id, memberID).Scan(&inviter, &inviterReward, &newMemberReward)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalid
	}
	if err != nil {
		return err
	}
	if inviter != nil {
		if err := points.AwardInvite(ctx, tx, *inviter, id, inviterReward, false); err != nil {
			return err
		}
	}
	if err := points.AwardInvite(ctx, tx, memberID, id, newMemberReward, true); err != nil {
		return err
	}
	return recordEvent(ctx, tx, "invite_redeemed", memberID)
}

func recordEvent(ctx context.Context, tx pgx.Tx, kind string, actorID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id) VALUES ($1, 0, 0, 0, $2)`, kind, actorID)
	return err
}

type Record struct {
	ID                          int64
	Code, Issuer, Member, State string
	Created                     time.Time
	Expires, Used               *time.Time
	Cost, Reward, NewReward     int64
	Total                       int64
}

func Records(ctx context.Context, pool *pgxpool.Pool, actorID int64, all bool, page int64) ([]Record, error) {
	rows, err := pool.Query(ctx, `SELECT i.id, i.code, COALESCE(issuer.username, ''), COALESCE(member.username, ''),
		CASE WHEN used_at IS NOT NULL THEN 'used' WHEN revoked_at IS NOT NULL THEN 'revoked'
			WHEN expires_at <= statement_timestamp() THEN 'expired' ELSE 'active' END,
		i.created_at, i.expires_at, i.used_at, i.cost, i.inviter_reward,
		CASE WHEN i.used_at IS NULL THEN COALESCE(i.registration_reward_override, i.new_member_reward) ELSE i.new_member_reward END, count(*) OVER ()
		FROM user_invites i LEFT JOIN users issuer ON issuer.id = i.inviter_id LEFT JOIN users member ON member.id = i.used_by
		WHERE $1 OR i.inviter_id = $2 ORDER BY i.id DESC LIMIT $3 OFFSET $4`, all, actorID, PageSize, (page-1)*PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Record])
}
