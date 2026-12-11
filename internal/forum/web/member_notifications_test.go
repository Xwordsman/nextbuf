package web

import (
	"testing"
	"time"
)

func TestNotificationPreferenceInput(t *testing.T) {
	tests := []struct {
		name     string
		field    string
		value    string
		wantOK   bool
		wantPath []string
	}{
		{name: "email frequency", field: "email_frequency", value: "hourly", wantOK: true, wantPath: []string{"notification_email_frequency"}},
		{name: "email digest", field: "email_digest", value: "weekly", wantOK: true, wantPath: []string{"notification_email_digest"}},
		{name: "site channel", field: "channel_reply_topic_site", value: "true", wantOK: true, wantPath: []string{"notification_channels", "reply_topic", "site"}},
		{name: "telegram channel is reserved", field: "channel_reply_topic_telegram", value: "true", wantOK: false},
		{name: "reserved official announcement", field: "official_email", value: "true", wantOK: false},
		{name: "locked security channel", field: "channel_security_site", value: "false", wantOK: false},
		{name: "retired node announcement channel", field: "channel_node_announcement_site", value: "true", wantOK: false},
		{name: "unknown frequency", field: "email_frequency", value: "monthly", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path, _, ok := notificationPreferenceInput(tt.field, tt.value)
			if ok != tt.wantOK {
				t.Fatalf("ok = %t, want %t", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if len(path) != len(tt.wantPath) {
				t.Fatalf("path = %v, want %v", path, tt.wantPath)
			}
			for index := range path {
				if path[index] != tt.wantPath[index] {
					t.Errorf("path[%d] = %q, want %q", index, path[index], tt.wantPath[index])
				}
			}
		})
	}
}

func TestNotificationFieldIsBoolean(t *testing.T) {
	for _, field := range []string{"site_enabled", "email_enabled", "quiet_hours", "browse_suppress", "channel_follower_site"} {
		if !notificationFieldIsBoolean(field) {
			t.Errorf("notificationFieldIsBoolean(%q) = false", field)
		}
	}
	for _, field := range []string{"email_frequency", "email_digest", "telegram_preview"} {
		if notificationFieldIsBoolean(field) {
			t.Errorf("notificationFieldIsBoolean(%q) = true", field)
		}
	}
}

func TestMemberNotificationsQuietAcrossMidnight(t *testing.T) {
	enabled := true
	prefs := memberPreferences{NotificationQuietHours: &enabled, NotificationQuietStart: "22:30", NotificationQuietEnd: "07:30"}
	for _, tc := range []struct {
		at   string
		want bool
	}{{"22:29", false}, {"22:30", true}, {"02:00", true}, {"07:29", true}, {"07:30", false}} {
		at, err := time.Parse("15:04", tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := memberNotificationsQuiet(prefs, at); got != tc.want {
			t.Errorf("quiet at %s = %t, want %t", tc.at, got, tc.want)
		}
	}
}
