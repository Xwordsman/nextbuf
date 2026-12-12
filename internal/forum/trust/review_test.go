package trust

import (
	"testing"
	"time"
)

func TestTrustReviewCutoff(t *testing.T) {
	cutoff := time.Date(2026, 12, 2, 4, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ now, want time.Time }{
		{cutoff.Add(-time.Second), cutoff.AddDate(0, 0, -1)},
		{cutoff.In(time.FixedZone("UTC+8", 8*60*60)), cutoff},
		{cutoff.Add(19 * time.Hour), cutoff},
	} {
		if got := trustReviewCutoff(tc.now); !got.Equal(tc.want) {
			t.Errorf("cutoff at %s = %s, want %s", tc.now, got, tc.want)
		}
	}
}

func TestRegularTrustThresholds(t *testing.T) {
	rules := DefaultRules()[3]
	const topicsInWindow, postsInWindow = 2000, 10000
	minimum := trustStats{
		topics: 200, posts: 500, days: 50, replies: 10,
		windowTopics: 250, windowPosts: 2000,
		likesGiven: 30, likesGot: 20, likeUsers: 5, likeDays: 7,
		flagged: 5, reporters: 5,
	}
	if !regularTrustMet(rules, minimum, topicsInWindow, postsInWindow, false) {
		t.Fatal("expected to qualify at the default minimums and reading caps")
	}

	retaining := minimum
	retaining.days, retaining.replies = 45, 9
	retaining.windowTopics, retaining.windowPosts = 225, 1800
	retaining.likesGiven, retaining.likesGot = 27, 18
	if regularTrustMet(rules, retaining, topicsInWindow, postsInWindow, false) ||
		!regularTrustMet(rules, retaining, topicsInWindow, postsInWindow, true) {
		t.Fatal("the 90 percent thresholds should only apply to retaining TL3")
	}

	for _, tc := range []struct {
		name   string
		change func(*trustStats)
	}{
		{"too few distinct people liking", func(s *trustStats) { s.likeUsers-- }},
		{"likes on too few days", func(s *trustStats) { s.likeDays-- }},
		{"below lifetime reading threshold", func(s *trustStats) { s.posts-- }},
		{"too many confirmed reported posts", func(s *trustStats) { s.flagged++ }},
		{"too many confirmed reporters", func(s *trustStats) { s.reporters++ }},
		{"recent penalty", func(s *trustStats) { s.penalized = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stats := retaining
			tc.change(&stats)
			if regularTrustMet(rules, stats, topicsInWindow, postsInWindow, true) {
				t.Fatal("expected the user to lose TL3")
			}
		})
	}
}

func TestProgressBeforeFinalReadingSecond(t *testing.T) {
	rules := DefaultRules()[1]
	stats := trustStats{topics: rules.Topics, posts: rules.Posts, seconds: rules.Minutes*60 - 1}
	preview := Progress{Status: []AccountStatus{{Met: true}}}
	preview.basicMetrics(stats, rules, nil, time.Now())
	preview.summarize()
	if preview.Percent != 99 || preview.Unmet != 1 || preview.Metrics[0].Remaining != 1 || basicTrustMet(rules, stats) {
		t.Fatalf("premature completion: %+v", preview)
	}
}

func TestProgressRetentionRoundsUp(t *testing.T) {
	rules := DefaultRules()[3]
	minimum := regularMinimums(rules, 42, 46, true)
	if minimum.windowTopics != 10 || minimum.windowPosts != 11 || minimum.likeUsers != 5 || minimum.likeDays != 7 {
		t.Fatalf("unexpected retention thresholds: %+v", minimum)
	}
	stats := minimum
	stats.topics, stats.posts = rules.Topics, rules.Posts
	stats.likeDays--
	preview := Progress{Level: 3, Status: []AccountStatus{{Met: true}}}
	preview.regularMetrics(stats, rules, minimum)
	preview.summarize()
	if preview.Unmet != 1 || regularTrustMet(rules, stats, 42, 46, true) {
		t.Fatalf("expected one unmet retention condition: %+v", preview)
	}
}
