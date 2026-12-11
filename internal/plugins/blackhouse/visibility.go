package blackhouse

import (
	"fmt"
	"time"
)

// These expressions use the content author's users row, aliased as u.
const RestrictedContent = `COALESCE(u.suspended_until > now() OR u.silenced_until > now(), false)`
const ContentRestriction = `CASE WHEN u.suspended_until > now() THEN 'suspend' WHEN u.silenced_until > now() THEN 'silence' ELSE '' END`
const ContentRestrictionEnd = `CASE WHEN u.suspended_until > now() THEN u.suspended_until WHEN u.silenced_until > now() THEN u.silenced_until END`

type Restriction string

func (r Restriction) Label() string {
	return "已" + r.action()
}

func (r Restriction) action() string {
	if r == "suspend" {
		return "封禁"
	}
	return "禁言"
}

func (r Restriction) Tooltip(ends *time.Time, localNow time.Time) string {
	if r == "" || ends == nil {
		return ""
	}
	if ends.Equal(PermanentDeadline()) {
		return "永久" + r.action() + " · 全站"
	}
	deadline := ends.In(localNow.Location())
	layout := "1 月 2 日 15:04"
	if deadline.Year() != localNow.Year() {
		layout = "2006 年 " + layout
	}
	remaining := ends.Sub(localNow)
	var duration string
	switch {
	case remaining >= time.Hour:
		duration = fmt.Sprintf("还有 %d 小时", remaining/time.Hour)
	case remaining >= time.Minute:
		duration = fmt.Sprintf("还有 %d 分钟", remaining/time.Minute)
	case remaining > 0:
		duration = "还有不到 1 分钟"
	default:
		duration = "已到期"
	}
	return r.action() + "到 " + deadline.Format(layout) + "，" + duration + " · 全站"
}

func (r Restriction) HidesContent() string {
	if r == "suspend" {
		return "作者已被封禁，此内容暂时隐藏。"
	}
	return "作者已被禁言，此内容暂时隐藏。"
}
