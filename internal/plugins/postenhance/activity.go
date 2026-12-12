package postenhance

import (
	"context"
	"crypto/rand"
	"math/big"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/points"
)

type Activity struct {
	TopicID, OwnerID, Remaining int64
	RemainingCount, Accepted    int
	Status                      string
	Config                      Config
	Deadline, ClosedAt          *time.Time
	Expired                     bool
}

func (a Activity) Open() bool { return a.Status == "open" && !a.Expired }

const activityColumns = `SELECT topic_id, COALESCE(owner_id, 0), remaining, remaining_count,
	COALESCE(accepted_position, 0), status, config, deadline, closed_at, COALESCE(deadline <= clock_timestamp(), false)
	FROM post_enhancements WHERE topic_id = $1`

func Lock(ctx context.Context, tx pgx.Tx, topicID int64) (Activity, error) {
	return scanActivity(tx.QueryRow(ctx, activityColumns+` FOR UPDATE`, topicID))
}

func scanActivity(row pgx.Row) (a Activity, err error) {
	err = row.Scan(&a.TopicID, &a.OwnerID, &a.Remaining, &a.RemainingCount, &a.Accepted, &a.Status, &a.Config, &a.Deadline, &a.ClosedAt, &a.Expired)
	return a, err
}

// Create is called once the topic and first post exist in the publishing transaction.
func Create(ctx context.Context, tx pgx.Tx, topicID, ownerID int64, c Config, s Settings) error {
	var balance int64
	var count int
	var chargeKind string
	var charge int64
	switch c.Kind {
	case Bounty:
		balance, charge, chargeKind = c.Amount, c.Amount, "enhance_bounty_fund"
	case Redpacket:
		balance, count, charge, chargeKind = c.Amount, c.Count, c.Amount, "enhance_packet_fund"
		if c.DrawsPacket() {
			c.Hours = PacketDrawHours
		}
	case Lottery:
		c.Amount, c.CreateCost = s.LotteryTicketPrice, s.LotteryCost
		charge, chargeKind = c.CreateCost, "enhance_lottery_create"
	}
	_, err := tx.Exec(ctx, `INSERT INTO post_enhancements (topic_id, owner_id, kind, config, deadline, remaining, remaining_count)
		VALUES ($1,$2,$3,$4,COALESCE($8::timestamptz,clock_timestamp()+NULLIF($5::int,0)*interval '1 hour'),$6,$7)`, topicID, ownerID, c.Kind, c, c.Hours, balance, count, c.DrawAt)
	if err != nil {
		return err
	}
	return points.SettleEnhancement(ctx, tx, topicID, ownerID, chargeKind, -charge)
}

func Vote(ctx context.Context, tx pgx.Tx, a Activity, userID int64, choices []int32) (bool, error) {
	if err := validateBallot(a, choices); err != nil {
		return false, err
	}
	result, err := tx.Exec(ctx, `INSERT INTO post_enhancement_members (topic_id, user_id, choices) VALUES ($1,$2,$3)
		ON CONFLICT (topic_id, user_id) DO NOTHING`, a.TopicID, userID, choices)
	return result.RowsAffected() != 0, err
}

func ChangeVote(ctx context.Context, tx pgx.Tx, a Activity, userID int64, choices []int32) (bool, error) {
	if err := validateBallot(a, choices); err != nil {
		return false, err
	}
	result, err := tx.Exec(ctx, `UPDATE post_enhancement_members SET choices=$3
		WHERE topic_id=$1 AND user_id=$2 AND choices IS DISTINCT FROM $3`, a.TopicID, userID, choices)
	return result.RowsAffected() != 0, err
}

func WithdrawVote(ctx context.Context, tx pgx.Tx, a Activity, userID int64) (bool, error) {
	if a.Config.Kind != Poll {
		return false, ErrInvalid
	}
	if !a.Open() {
		return false, ErrClosed
	}
	result, err := tx.Exec(ctx, `DELETE FROM post_enhancement_members WHERE topic_id=$1 AND user_id=$2`, a.TopicID, userID)
	return result.RowsAffected() != 0, err
}

func validateBallot(a Activity, choices []int32) error {
	if a.Config.Kind != Poll || len(choices) < 1 || len(choices) > a.Config.Choices {
		return ErrInvalid
	}
	slices.Sort(choices)
	for i, choice := range choices {
		if choice < 1 || int(choice) > len(a.Config.Options) || i > 0 && choices[i-1] == choice {
			return ErrInvalid
		}
	}
	if !a.Open() {
		return ErrClosed
	}
	return nil
}

func Adopt(ctx context.Context, tx pgx.Tx, a Activity, userID, postID int64, position int) (bool, error) {
	if a.Config.Kind != Bounty || !a.Open() {
		return false, ErrClosed
	}
	if userID == a.OwnerID || position < 2 || postID < 1 {
		return false, ErrReply
	}
	if err := points.SettleEnhancement(ctx, tx, a.TopicID, userID, "enhance_bounty_award", a.Remaining); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO post_enhancement_members (topic_id, user_id, post_id, amount) VALUES ($1,$2,$3,$4)`, a.TopicID, userID, postID, a.Remaining); err != nil {
		return false, err
	}
	_, err := tx.Exec(ctx, `UPDATE post_enhancements SET status='settled', closed_at=clock_timestamp(), remaining=0, accepted_position=$2 WHERE topic_id=$1`, a.TopicID, position)
	return err == nil, err
}

var lotteryPurchaseKeyPattern = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)

// A purchase under review retains the terms shown to the buyer.
type Purchase struct {
	Key     string
	Tickets int
	Reply   string
}

// Join runs under the activity lock. Publish only after validating the first purchase,
// before any debit or membership write so that a pending review can commit on its own.
func Join(ctx context.Context, tx pgx.Tx, a Activity, userID, postID int64, level int, pointsEnabled bool, purchase Purchase, publish func() (int64, error)) (bool, error) {
	tickets, purchaseKey := purchase.Tickets, purchase.Key
	if a.Config.Kind != Lottery || !a.Open() {
		return false, ErrClosed
	}
	if userID == a.OwnerID && a.Config.LegacyReply == "" || a.Config.Amount > 0 && !pointsEnabled {
		return false, ErrDenied
	}
	if a.Config.Entry == "reply" && postID == 0 {
		return false, ErrReply
	}
	if level < a.Config.MinTrust {
		return false, ErrLotteryLevel
	}
	if purchaseKey != "" {
		if !a.Config.PaidLottery() || !lotteryPurchaseKeyPattern.MatchString(purchaseKey) {
			return false, ErrInvalid
		}
		if paid, err := points.HasLotteryPurchase(ctx, tx, a.TopicID, userID, purchaseKey); err != nil || paid {
			return false, err
		}
	}
	var count, held int
	var expired bool
	if err := tx.QueryRow(ctx, `SELECT count(m.user_id), COALESCE(max(m.tickets) FILTER (WHERE m.user_id=$2),0),
		COALESCE(a.deadline <= clock_timestamp(), false)
		FROM post_enhancements a LEFT JOIN post_enhancement_members m USING (topic_id)
		WHERE a.topic_id=$1 GROUP BY a.deadline`, a.TopicID, userID).Scan(&count, &held, &expired); err != nil {
		return false, err
	}
	// Legacy forms without a purchase key can still enroll once.
	if held > 0 && purchaseKey == "" {
		return false, nil
	}
	if held > 0 && purchase.Reply != "" {
		return false, ErrLotteryChanged
	}
	if expired {
		return false, ErrClosed
	}
	minimum, remaining := a.Config.purchaseRange(held)
	if tickets < minimum || tickets > remaining {
		return false, ErrLotteryTickets
	}
	if held == 0 && a.Config.LegacyReply == "" && count >= a.Config.ParticipantLimit() {
		return false, ErrFull
	}
	amount := a.Config.Amount * int64(tickets)
	if held == 0 && publish != nil {
		var enough bool
		if err := tx.QueryRow(ctx, `SELECT copper_balance >= $2 FROM users WHERE id=$1`, userID, amount).Scan(&enough); err != nil {
			return false, err
		}
		if !enough {
			return false, points.ErrInsufficient
		}
		var err error
		postID, err = publish()
		if err != nil {
			return false, err
		}
	}
	joined, err := tx.Exec(ctx, `INSERT INTO post_enhancement_members (topic_id,user_id,post_id,amount,tickets)
		SELECT $1,$2,NULLIF($3::bigint,0),$4,$5 WHERE $6::timestamptz IS NULL OR $6 > clock_timestamp()
		ON CONFLICT (topic_id,user_id) DO UPDATE SET amount=post_enhancement_members.amount+EXCLUDED.amount,
			tickets=post_enhancement_members.tickets+EXCLUDED.tickets`, a.TopicID, userID, postID, amount, tickets, a.Deadline)
	if err != nil {
		return false, err
	}
	if joined.RowsAffected() == 0 {
		return false, ErrClosed
	}
	if purchaseKey != "" {
		err = points.ChargeLotteryPurchase(ctx, tx, a.TopicID, userID, purchaseKey, amount)
	} else {
		err = points.SettleEnhancement(ctx, tx, a.TopicID, userID, "enhance_lottery_join", -amount)
	}
	return err == nil, err
}

func BumpLotteryReply(ctx context.Context, tx pgx.Tx, topicID int64) (bool, error) {
	updated, err := tx.Exec(ctx, `UPDATE post_enhancements SET last_reply_bump_at=clock_timestamp()
		WHERE topic_id=$1 AND (last_reply_bump_at IS NULL OR last_reply_bump_at <= clock_timestamp() - interval '10 minutes')`, topicID)
	return updated.RowsAffected() == 1, err
}

// LockCancellationUsers runs before the caller takes any user locks for this transaction.
func LockCancellationUsers(ctx context.Context, tx pgx.Tx, topicID, actorID int64, includePostRewards bool) error {
	_, err := tx.Exec(ctx, `SELECT u.id FROM users u WHERE u.id IN (
		SELECT $2::bigint UNION ALL
		SELECT owner_id FROM post_enhancements WHERE topic_id=$1 AND status='open' AND (remaining>0 OR kind='lottery') UNION ALL
		SELECT m.user_id FROM post_enhancement_members m JOIN post_enhancements a USING (topic_id)
			WHERE a.topic_id=$1 AND a.status='open' AND a.kind='lottery' AND m.amount>0 UNION ALL
		SELECT user_id FROM point_entries WHERE $3 AND topic_id=$1 AND amount>0 AND revoked_at IS NULL
	) ORDER BY u.id FOR NO KEY UPDATE`, topicID, actorID, includePostRewards)
	return err
}

func Cancel(ctx context.Context, tx pgx.Tx, a Activity) (bool, error) {
	return refundActivity(ctx, tx, a, "cancelled")
}

func refundActivity(ctx context.Context, tx pgx.Tx, a Activity, status string) (bool, error) {
	if a.Status != "open" {
		return false, nil
	}
	refund := a.Remaining
	if a.Config.Kind == Lottery {
		refund = a.Config.CreateCost
		rows, err := tx.Query(ctx, `SELECT user_id,amount FROM post_enhancement_members WHERE topic_id=$1 AND user_id IS NOT NULL AND amount>0 ORDER BY user_id`, a.TopicID)
		if err != nil {
			return false, err
		}
		type payment struct{ UserID, Amount int64 }
		payments, err := pgx.CollectRows(rows, pgx.RowToStructByPos[payment])
		if err != nil {
			return false, err
		}
		for _, p := range payments {
			if err := points.SettleEnhancement(ctx, tx, a.TopicID, p.UserID, "enhance_lottery_refund", p.Amount); err != nil {
				return false, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE post_enhancement_members SET refunded_at=clock_timestamp() WHERE topic_id=$1 AND user_id IS NOT NULL AND amount>0`, a.TopicID); err != nil {
			return false, err
		}
	}
	if a.OwnerID == 0 {
		refund = 0
	}
	if err := points.SettleEnhancement(ctx, tx, a.TopicID, a.OwnerID, "enhance_refund", refund); err != nil {
		return false, err
	}
	_, err := tx.Exec(ctx, `UPDATE post_enhancements SET status=$3, closed_at=clock_timestamp(), refund=$2, remaining=0, remaining_count=0 WHERE topic_id=$1`, a.TopicID, refund, status)
	return err == nil, err
}

func Draw(ctx context.Context, tx pgx.Tx, a Activity, manual bool) (string, error) {
	if a.Config.Kind != Lottery || a.Status != "open" || manual != a.Config.LegacyManualDraw || !manual && !a.Expired {
		return "", nil
	}
	if a.Config.TicketLottery() && a.Config.Amount > 0 {
		if err := LockCancellationUsers(ctx, tx, a.TopicID, a.OwnerID, false); err != nil {
			return "", err
		}
	}
	var limit *int
	if a.Config.LegacyReply != "" {
		// PHP draws from the first 500 registrations, including when more users enrolled.
		legacyLimit := 500
		limit = &legacyLimit
	}
	rows, err := tx.Query(ctx, `SELECT id,tickets,amount FROM post_enhancement_members WHERE topic_id=$1 AND user_id IS NOT NULL ORDER BY id LIMIT $2`, a.TopicID, limit)
	if err != nil {
		return "", err
	}
	type entry struct {
		ID      int64
		Tickets int64
		Amount  int64
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
	if err != nil {
		return "", err
	}
	if a.Config.TicketLottery() && (len(members) < a.Config.MinPeople || a.OwnerID == 0) {
		_, err := refundActivity(ctx, tx, a, "failed")
		return "lottery_failed", err
	}
	var ticketCount, proceeds int64
	for _, member := range members {
		ticketCount += member.Tickets
		proceeds += member.Amount
	}
	for index, prize := range a.Config.Prizes {
		for slot := 1; slot <= prize.Quota && len(members) != 0; slot++ {
			value, err := rand.Int(rand.Reader, big.NewInt(ticketCount))
			if err != nil {
				return "", err
			}
			winner := 0
			for ticket := value.Int64(); ticket >= members[winner].Tickets; winner++ {
				ticket -= members[winner].Tickets
			}
			if _, err := tx.Exec(ctx, `UPDATE post_enhancement_members SET prize=$2, prize_slot=$3 WHERE id=$1`, members[winner].ID, index+1, slot); err != nil {
				return "", err
			}
			ticketCount -= members[winner].Tickets
			members[winner] = members[len(members)-1]
			members = members[:len(members)-1]
		}
	}
	if a.Config.TicketLottery() {
		if err := points.SettleEnhancement(ctx, tx, a.TopicID, a.OwnerID, "enhance_lottery_payout", proceeds); err != nil {
			return "", err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE post_enhancements SET status='settled', closed_at=clock_timestamp() WHERE topic_id=$1`, a.TopicID)
	return "lottery_drawn", err
}

func Due(ctx context.Context, db *pgxpool.Pool) ([]int64, error) {
	rows, err := db.Query(ctx, `SELECT a.topic_id FROM post_enhancements a JOIN topics t ON t.id=a.topic_id JOIN nodes n ON n.id=t.node_id
		WHERE a.status='open' AND a.deadline <= now()
		AND ((a.kind='lottery' AND a.config->'LegacyManualDraw' IS DISTINCT FROM 'true'::jsonb
			AND (a.config ? 'DrawAt' OR (NOT t.is_hidden AND t.deleted_at IS NULL AND n.is_public)))
			OR (a.kind='redpacket' AND a.config->>'Entry'='draw'))
		ORDER BY a.deadline,a.topic_id LIMIT 50`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
