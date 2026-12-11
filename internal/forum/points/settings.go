package points

const MaxGiftFeePercent = 100

type Rule struct {
	Mode   string `json:"mode"`
	Amount int64  `json:"amount"`
	Daily  int64  `json:"daily"`
}

func (rule Rule) Cost() int64 {
	if rule.Mode == "charge" {
		return rule.Amount
	}
	return 0
}

type Settings struct {
	Enabled        bool   `json:"enabled"`
	Name           string `json:"name"`
	Initial        int64  `json:"initial"`
	Topic          Rule   `json:"topic"`
	Reply          Rule   `json:"reply"`
	OwnerAward     int64  `json:"owner_award"`
	LikeCost       int64  `json:"like_cost"`
	LikeAward      int64  `json:"like_award"`
	GiftFeePercent int64  `json:"gift_fee_percent"`
	DailyTotal     int64  `json:"daily_total"`
	PairLimit      int64  `json:"pair_limit"`
	TopicLimit     int64  `json:"topic_limit"`
	MinLetters     int64  `json:"min_letters"`
}

func (settings Settings) InteractionRewards() bool {
	return settings.Enabled && settings.DailyTotal > 0 && settings.PairLimit > 0 && settings.TopicLimit > 0
}
