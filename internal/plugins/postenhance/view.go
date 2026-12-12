package postenhance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/topics"
)

const WinsPath = "/lottery-wins"

type Option struct {
	Index    int
	Label    string
	Votes    int64
	Percent  int64
	Selected bool
}

type LotteryParticipant struct {
	Username  string
	Name      string
	AvatarKey string
}

type LotteryPrize struct {
	Label, Reward string
	Quota         int
	Winners       []LotteryParticipant
}

// Older lotteries stored the prize description in both fields.
func (p Prize) display(rank int) LotteryPrize {
	if p.Name != "" && p.Reward != "" && p.Name != p.Reward {
		return LotteryPrize{Label: p.Name, Reward: p.Reward, Quota: p.Quota}
	}
	numerals := [...]string{"一", "二", "三", "四", "五", "六", "七", "八", "九", "十",
		"十一", "十二", "十三", "十四", "十五", "十六", "十七", "十八", "十九", "二十"}
	label := fmt.Sprintf("第%d奖", rank)
	if rank > 0 && rank <= len(numerals) {
		label = numerals[rank-1] + "等奖"
	}
	reward := p.Reward
	if reward == "" {
		reward = p.Name
	}
	return LotteryPrize{Label: label, Reward: reward, Quota: p.Quota}
}

type LotteryRosterEntry struct {
	Username, Name, AvatarKey string
	Tickets                   int
	Prize                     int
}

func (p LotteryRosterEntry) TicketShare(total int64) string {
	return fmt.Sprintf("%.1f%%", float64(p.Tickets)*100/float64(total))
}

type LotteryRoster struct {
	Participants []LotteryRosterEntry
	Tickets      int64
	prizes       []Prize
}

func (r LotteryRoster) PrizeLabel(rank int) string {
	if rank < 1 || rank > len(r.prizes) {
		return ""
	}
	return r.prizes[rank-1].display(rank).Label
}

type PacketReplyClaim struct {
	Amount int64
	Best   bool
}

func ReadLotteryRoster(ctx context.Context, db *pgxpool.Pool, topicID, viewerID int64) (LotteryRoster, error) {
	var roster LotteryRoster
	err := db.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(jsonb_build_object('Username', u.username, 'Name', u.display_name,
			'AvatarKey', COALESCE(u.avatar_key,''), 'Tickets', m.tickets,
			'Prize', CASE WHEN a.status='settled' THEN m.prize END) ORDER BY m.created_at, m.id)
			FILTER (WHERE u.id IS NOT NULL), '[]'::jsonb), COALESCE(sum(m.tickets) FILTER (WHERE u.id IS NOT NULL),0),
		CASE WHEN a.status='settled' THEN (SELECT jsonb_agg(prize - 'Codes' ORDER BY idx)
			FROM jsonb_array_elements(a.config->'Prizes') WITH ORDINALITY AS entries(prize,idx)) END
		FROM post_enhancements a JOIN topics t ON t.id=a.topic_id JOIN nodes n ON n.id=t.node_id
		LEFT JOIN post_enhancement_members m ON m.topic_id=a.topic_id AND m.user_id IS NOT NULL
		LEFT JOIN users u ON u.id=m.user_id
		WHERE a.topic_id=$1 AND a.kind='lottery' AND `+topics.PublicFilter+`
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id,blocked_id) IN (($2,a.owner_id),(a.owner_id,$2)))
		GROUP BY a.topic_id`, topicID, viewerID).Scan(&roster.Participants, &roster.Tickets, &roster.prizes)
	return roster, err
}

type Detail struct {
	Activity
	Options                                       []Option
	Counts                                        bool
	Participated, CanJoin, CanAdopt, AcceptedLive bool
	UsesReply, Blocked                            bool
	Count                                         int64
	LotteryParticipants                           []LotteryParticipant
	LotteryPrizes                                 []LotteryPrize
	PurchasePending                               bool
	TicketCount                                   int64
	MyTickets, PurchaseMinimum, TicketsRemaining  int
	Received                                      int64
	Prize                                         string
	ReplyClaims                                   map[int]PacketReplyClaim
	PacketBest                                    string
	PacketBestAmount                              int64
	PacketClaimed                                 int
}

func (d Detail) LotteryFull() bool { return d.Count >= int64(d.Config.ParticipantLimit()) }
func (d Detail) OtherLotteryParticipants() int64 {
	return max(0, d.Count-int64(len(d.LotteryParticipants)))
}

func Read(ctx context.Context, db *pgxpool.Pool, topicID, userID int64) (Detail, error) {
	a, err := scanActivity(db.QueryRow(ctx, activityColumns, topicID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Detail{}, nil
	}
	if err != nil {
		return Detail{}, err
	}
	detail := Detail{Activity: a, UsesReply: a.Config.Entry == "reply"}
	if a.Config.Kind == Poll {
		err := detail.readPoll(ctx, db, userID)
		return detail, err
	}
	var prize int
	var replyDeadline *time.Time
	if a.Config.DrawsPacket() {
		replyDeadline = a.Deadline
	}
	err = db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM post_enhancement_members WHERE topic_id=$1 AND user_id=$2),
		COALESCE((SELECT amount FROM post_enhancement_members WHERE topic_id=$1 AND user_id=$2),0),
		COALESCE((SELECT prize FROM post_enhancement_members WHERE topic_id=$1 AND user_id=$2),0),
		EXISTS(SELECT 1 FROM posts p JOIN users u ON u.id=p.author_id
			WHERE p.topic_id=$1 AND p.author_id=$2 AND `+visibleActivityReply+`
			AND ($5::timestamptz IS NULL OR (p.created_at<$5 AND `+packetDrawAccount+`))),
		EXISTS(SELECT 1 FROM posts WHERE topic_id=$1 AND position=$3 AND NOT is_hidden AND deleted_at IS NULL AND destroyed_at IS NULL),
		EXISTS(SELECT 1 FROM user_blocks WHERE (user_id,blocked_id) IN (($2,$4),($4,$2)))`, topicID, userID, a.Accepted, a.OwnerID, replyDeadline).
		Scan(&detail.Participated, &detail.Received, &prize, &detail.CanJoin, &detail.AcceptedLive, &detail.Blocked)
	if err != nil {
		return Detail{}, err
	}
	if a.Status == "settled" && prize > 0 && prize <= len(a.Config.Prizes) {
		winnerPrize := a.Config.Prizes[prize-1]
		detail.Prize = winnerPrize.Name
		if winnerPrize.Reward != "" && winnerPrize.Reward != winnerPrize.Name {
			detail.Prize += " · " + winnerPrize.Reward
		}
	}
	for i := range detail.Config.Prizes {
		detail.Config.Prizes[i].Codes = nil
	}
	if a.Config.Kind == Lottery {
		for i, prize := range a.Config.Prizes {
			detail.LotteryPrizes = append(detail.LotteryPrizes, prize.display(i+1))
		}
		if a.Status == "settled" {
			err := detail.readLotteryResults(ctx, db)
			return detail, err
		}
		if err := db.QueryRow(ctx, `SELECT count(*), COALESCE(sum(tickets),0), COALESCE(max(tickets) FILTER (WHERE user_id=$2),0),
			EXISTS (SELECT 1 FROM content_reviews WHERE author_id=$2 AND topic_id=$1 AND resolved_at IS NULL AND payload ? 'Purchase'),
			COALESCE((SELECT jsonb_agg(jsonb_build_object('Username', p.username, 'Name', p.name, 'AvatarKey', p.avatar_key) ORDER BY p.id DESC)
			FROM (SELECT m.id, u.username, COALESCE(NULLIF(u.display_name,''),u.username) AS name, COALESCE(u.avatar_key,'') AS avatar_key
				FROM post_enhancement_members m JOIN users u ON u.id=m.user_id
				WHERE m.topic_id=$1 ORDER BY m.id DESC LIMIT 12) p), '[]'::jsonb)
			FROM post_enhancement_members WHERE topic_id=$1 AND user_id IS NOT NULL`, topicID, userID).
			Scan(&detail.Count, &detail.TicketCount, &detail.MyTickets, &detail.PurchasePending, &detail.LotteryParticipants); err != nil {
			return Detail{}, err
		}
		detail.PurchaseMinimum, detail.TicketsRemaining = a.Config.purchaseRange(detail.MyTickets)
	}
	if a.Config.Kind == Redpacket {
		if err := detail.readPacketClaims(ctx, db); err != nil {
			return Detail{}, err
		}
	}
	return detail, nil
}

func (d *Detail) readLotteryResults(ctx context.Context, db *pgxpool.Pool) error {
	rows, err := db.Query(ctx, `SELECT COALESCE(m.prize,0), count(m.user_id),
		COALESCE(sum(m.tickets) FILTER (WHERE m.user_id IS NOT NULL),0),
		jsonb_agg(jsonb_build_object('Username', u.username, 'Name', COALESCE(NULLIF(u.display_name,''),u.username,'已注销用户'),
			'AvatarKey', COALESCE(u.avatar_key,'')) ORDER BY m.prize_slot) FILTER (WHERE m.prize IS NOT NULL)
		FROM post_enhancement_members m LEFT JOIN users u ON m.prize IS NOT NULL AND u.id=m.user_id
		WHERE m.topic_id=$1 GROUP BY m.prize`, d.TopicID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var rank int
		var people, tickets int64
		var winners []LotteryParticipant
		if err := rows.Scan(&rank, &people, &tickets, &winners); err != nil {
			return err
		}
		d.Count += people
		d.TicketCount += tickets
		if rank > 0 && rank <= len(d.LotteryPrizes) {
			d.LotteryPrizes[rank-1].Winners = winners
		}
	}
	return rows.Err()
}

func (d *Detail) readPoll(ctx context.Context, db *pgxpool.Pool, userID int64) error {
	var selected []int32
	var counts map[int]int64
	legacyResults := d.Config.Results == "legacy-after-vote"
	afterVote := d.Config.Results == "after-vote" || legacyResults
	showResults := d.Config.Results == "public" || d.Config.Results == "after-close" && !d.Open() ||
		legacyResults && (!d.Open() || userID > 0 && userID == d.OwnerID)
	// The viewer's ballot and the visible totals use the same snapshot during edits.
	err := db.QueryRow(ctx, `WITH my_ballot AS (
			SELECT choices FROM post_enhancement_members WHERE topic_id=$1 AND user_id=$2
		), ballots AS (
			SELECT choices FROM post_enhancement_members WHERE topic_id=$1
			AND ($4 OR ($5 AND EXISTS (SELECT 1 FROM my_ballot)))
		), tallies AS (
			SELECT choice, count(*) AS votes FROM ballots CROSS JOIN LATERAL unnest(choices) AS choice GROUP BY choice
		)
		SELECT EXISTS (SELECT 1 FROM my_ballot), (SELECT choices FROM my_ballot), (SELECT count(*) FROM ballots),
			COALESCE((SELECT jsonb_object_agg(choice,votes) FROM tallies),'{}'::jsonb),
			EXISTS (SELECT 1 FROM user_blocks WHERE (user_id,blocked_id) IN (($2,$3),($3,$2)))`,
		d.TopicID, userID, d.OwnerID, showResults, afterVote).
		Scan(&d.Participated, &selected, &d.Count, &counts, &d.Blocked)
	if err != nil {
		return err
	}
	d.Counts = showResults || afterVote && d.Participated
	chosen := make(map[int32]bool, len(selected))
	for _, choice := range selected {
		chosen[choice] = true
	}
	for i, label := range d.Config.Options {
		index := i + 1
		option := Option{Index: index, Label: label, Votes: counts[index], Selected: chosen[int32(index)]}
		if d.Count > 0 {
			option.Percent = (100*option.Votes + d.Count/2) / d.Count
		}
		d.Options = append(d.Options, option)
	}
	return nil
}

func (d *Detail) readPacketClaims(ctx context.Context, db *pgxpool.Pool) error {
	rows, err := db.Query(ctx, `SELECT COALESCE(p.position,0), m.amount,
		COALESCE(NULLIF(u.display_name,''),u.username,'已注销用户'), m.legacy_packet_best
		FROM post_enhancement_members m LEFT JOIN posts p ON p.id=m.post_id LEFT JOIN users u ON u.id=m.user_id
		WHERE m.topic_id=$1 ORDER BY m.amount DESC,m.id`, d.TopicID)
	if err != nil {
		return err
	}
	type claim struct {
		Position   int
		Amount     int64
		Name       string
		LegacyBest *bool
	}
	claims, err := pgx.CollectRows(rows, pgx.RowToStructByPos[claim])
	if err != nil {
		return err
	}
	d.ReplyClaims = make(map[int]PacketReplyClaim, len(claims))
	d.PacketClaimed = len(claims)
	hasBest := len(claims) > 0 && len(claims) == d.Config.Count && d.Config.Random && d.Status == "settled"
	for i, claim := range claims {
		best := hasBest && i == 0
		if claim.LegacyBest != nil {
			best = *claim.LegacyBest
		}
		if best {
			d.PacketBest, d.PacketBestAmount = claim.Name, claim.Amount
		}
		if claim.Position > 0 {
			d.ReplyClaims[claim.Position] = PacketReplyClaim{Amount: claim.Amount, Best: best}
		}
	}
	return nil
}

type Win struct {
	TopicID           int64
	Title, Name, Code string
	Total             int64
}

const WinPageSize = 25

func Wins(ctx context.Context, db *pgxpool.Pool, userID, page int64) ([]Win, error) {
	rows, err := db.Query(ctx, `SELECT a.topic_id,
		CASE WHEN n.is_public AND NOT t.is_hidden AND t.deleted_at IS NULL THEN t.title ELSE '' END,
		concat_ws(' · ', a.config->'Prizes'->(m.prize-1)->>'Name', NULLIF(NULLIF(a.config->'Prizes'->(m.prize-1)->>'Reward',''), a.config->'Prizes'->(m.prize-1)->>'Name')),
		COALESCE(a.config->'Prizes'->(m.prize-1)->'Codes'->>(m.prize_slot-1),''),count(*) OVER ()
		FROM post_enhancement_members m JOIN post_enhancements a USING (topic_id)
		LEFT JOIN topics t ON t.id=a.topic_id LEFT JOIN nodes n ON n.id=t.node_id
		WHERE m.user_id=$1 AND m.prize IS NOT NULL ORDER BY a.closed_at DESC,a.topic_id DESC LIMIT $2 OFFSET $3`, userID, WinPageSize, (page-1)*WinPageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Win])
}
