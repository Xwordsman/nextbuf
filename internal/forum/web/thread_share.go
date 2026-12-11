package web

import "nextbuf/internal/forum/topics"

type threadShareMenuData struct {
	URL      string
	Author   string
	Username string
	Date     string
	Position int
	Floor    int
}

func threadShareMenu(url string, post topics.Post, date string, floor int) threadShareMenuData {
	return threadShareMenuData{URL: url, Author: post.Author, Username: post.Username, Date: date, Position: post.Position, Floor: floor}
}
