package aiagents

import (
	"errors"
	"slices"
	"testing"
)

func TestReplyOperatorPermissions(t *testing.T) {
	settings := Settings{Enabled: true}
	if settings.CanReplyAs(1) {
		t.Fatal("an existing installation must require explicit authorization")
	}
	ids, err := ParseReplyOperators(" 1，25、1\n108, 25 ")
	if err != nil || !slices.Equal(ids, []int64{1, 25, 108}) {
		t.Fatalf("parsed %v, %v", ids, err)
	}
	settings.ReplyOperatorIDs = ids
	if !settings.CanReplyAs(1) || !settings.CanReplyAs(108) || settings.CanReplyAs(10) || settings.CanReplyAs(0) {
		t.Fatal("reply permissions must match exact member IDs")
	}
	settings.Enabled = false
	if settings.CanReplyAs(1) {
		t.Fatal("disabling the plugin must revoke access")
	}
	for _, input := range []string{"1,0", "1,-2", "1,+2", "1,abc", "9223372036854775808"} {
		if ids, err := ParseReplyOperators(input); !errors.Is(err, ErrReplyOperators) || len(ids) != 0 {
			t.Errorf("%q produced partial authorization %v, %v", input, ids, err)
		}
	}
	if ids, err := ParseReplyOperators(""); err != nil || len(ids) != 0 {
		t.Fatal("clearing the list must revoke all access")
	}
}
