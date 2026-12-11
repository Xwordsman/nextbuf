package postenhance

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/points"
)

// Claim pays a share of an immediate packet. The caller holds the topic and activity locks.
func Claim(ctx context.Context, tx pgx.Tx, a Activity, userID, postID int64) (bool, error) {
	if a.Config.Kind != Redpacket || a.Config.DrawsPacket() || a.Config.LegacyPacketUnavailable || !a.Open() || a.RemainingCount == 0 {
		return false, ErrClosed
	}
	if userID == a.OwnerID {
		return false, ErrDenied
	}
	if a.Config.Entry == PacketOnReply && postID == 0 {
		return false, ErrReply
	}
	changed, err := payPacketShare(ctx, tx, &a, userID, postID)
	if err != nil || !changed {
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE post_enhancements SET remaining=$2, remaining_count=$3,
		status=CASE WHEN $3=0 THEN 'settled' ELSE status END,
		closed_at=CASE WHEN $3=0 THEN clock_timestamp() ELSE closed_at END WHERE topic_id=$1`, a.TopicID, a.Remaining, a.RemainingCount)
	return err == nil, err
}

type PacketReplyResult int

const (
	PacketReplyNone PacketReplyResult = iota
	PacketReplyClaimed
	PacketReplyEntered
)

func OnReply(ctx context.Context, tx pgx.Tx, topicID, actorID, postID int64) (PacketReplyResult, error) {
	a, err := Lock(ctx, tx, topicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PacketReplyNone, nil
	}
	if err != nil || a.Config.Kind != Redpacket || a.Status != "open" || a.OwnerID == actorID {
		return PacketReplyNone, err
	}
	enabled, err := EnabledForWrite(ctx, tx)
	if err != nil || !enabled {
		return PacketReplyNone, err
	}
	if a.Config.DrawsPacket() {
		// The draw uses the first eligible reply per account. Use its deadline even if it passed after the insert.
		var first bool
		err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT p.id=$5 FROM posts p JOIN users u ON u.id=p.author_id
			WHERE p.topic_id=$1 AND p.created_at<$2 AND p.author_id=$4 AND `+visibleActivityReply+`
			AND `+packetDrawAccount+`
			AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id,blocked_id) IN ((u.id,$3),($3,u.id)))
			ORDER BY p.position LIMIT 1), false)`, topicID, a.Deadline, a.OwnerID, actorID, postID).Scan(&first)
		if err == nil && first {
			return PacketReplyEntered, nil
		}
		return PacketReplyNone, err
	}
	if !a.Open() || a.Config.LegacyPacketUnavailable || a.Config.Entry != PacketOnReply {
		return PacketReplyNone, nil
	}
	var denied bool
	if err := tx.QueryRow(ctx, `SELECT is_bot OR EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN (($1,$2),($2,$1)))
		FROM users WHERE id=$1`, actorID, a.OwnerID).Scan(&denied); err != nil || denied {
		return PacketReplyNone, err
	}
	claimed, err := Claim(ctx, tx, a, actorID, postID)
	if claimed {
		return PacketReplyClaimed, nil
	}
	return PacketReplyNone, err
}

type PacketWinner struct{ UserID, PostID int64 }

const packetDrawAccount = `NOT u.is_bot AND (u.suspended_until > now() OR u.silenced_until > now()) IS NOT TRUE`
const visibleActivityReply = `p.position>1 AND NOT p.is_hidden AND p.deleted_at IS NULL AND p.destroyed_at IS NULL`

// DrawPacket settles a packet under the topic and activity locks, with at most one share per replier.
func DrawPacket(ctx context.Context, tx pgx.Tx, a Activity) ([]PacketWinner, error) {
	if !a.Config.DrawsPacket() || a.Status != "open" || !a.Expired {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `WITH replies AS (
		SELECT DISTINCT ON (p.author_id) p.author_id,p.id FROM posts p JOIN users u ON u.id=p.author_id
		WHERE p.topic_id=$1 AND p.created_at<$2 AND p.author_id<>$3 AND `+visibleActivityReply+`
		AND `+packetDrawAccount+`
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id,blocked_id) IN ((u.id,$3),($3,u.id)))
		ORDER BY p.author_id,p.position
	), winners AS MATERIALIZED (
		SELECT author_id,id,gen_random_uuid() AS draw_order FROM replies ORDER BY draw_order LIMIT $4
	), locked_users AS MATERIALIZED (
		SELECT id FROM users WHERE id=$3 OR id IN (SELECT author_id FROM winners) ORDER BY id FOR NO KEY UPDATE
	)
	SELECT w.author_id,w.id FROM winners w JOIN locked_users u ON u.id=w.author_id
	ORDER BY w.draw_order`, a.TopicID, a.Deadline, a.OwnerID, a.RemainingCount)
	if err != nil {
		return nil, err
	}
	winners, err := pgx.CollectRows(rows, pgx.RowToStructByPos[PacketWinner])
	if err != nil {
		return nil, err
	}
	paid := winners[:0]
	for _, winner := range winners {
		changed, err := payPacketShare(ctx, tx, &a, winner.UserID, winner.PostID)
		if err != nil {
			return nil, err
		}
		if changed {
			paid = append(paid, winner)
		}
	}
	// Refund unassigned shares as part of the draw transaction.
	_, err = refundActivity(ctx, tx, a, "settled")
	return paid, err
}

func payPacketShare(ctx context.Context, tx pgx.Tx, a *Activity, userID, postID int64) (bool, error) {
	count := int64(a.RemainingCount)
	amount := a.Remaining / count
	if shares := a.Config.LegacyPacketShares; len(shares) > 0 {
		if len(shares) < a.RemainingCount {
			return false, ErrInvalid
		}
		// PHP stores the unpaid shares in the original payout order.
		unpaid := shares[len(shares)-a.RemainingCount:]
		balance := a.Remaining
		for _, share := range unpaid {
			if share <= 0 || share > balance {
				return false, ErrInvalid
			}
			balance -= share
		}
		if balance != 0 {
			return false, ErrInvalid
		}
		amount = unpaid[0]
	} else if a.Config.Random && count > 1 {
		limit := min(2*a.Remaining/count, a.Remaining-count+1)
		draw, err := rand.Int(rand.Reader, big.NewInt(limit))
		if err != nil {
			return false, err
		}
		amount = 1 + draw.Int64()
	}
	result, err := tx.Exec(ctx, `INSERT INTO post_enhancement_members (topic_id,user_id,post_id,amount,packet_notification_at)
		VALUES ($1,$2,NULLIF($3,0),$4,clock_timestamp())
		ON CONFLICT (topic_id,user_id) DO NOTHING`, a.TopicID, userID, postID, amount)
	if err != nil || result.RowsAffected() == 0 {
		return false, err
	}
	if err := points.SettleEnhancement(ctx, tx, a.TopicID, userID, "enhance_packet_claim", amount); err != nil {
		return false, err
	}
	a.Remaining -= amount
	a.RemainingCount--
	return true, nil
}
