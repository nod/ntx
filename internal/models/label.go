package models

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxSummary is the longest summary, in characters.
const MaxSummary = 200

// The days a post can be dated. A year below 1000 is one typed with two
// digits: a browser's date box makes 0019 of 19.
const (
	MinPostDate = "1000-01-01"
	MaxPostDate = "9999-12-31"
)

// dayFormat is how PostDate is written, and what a browser's date box sends.
const dayFormat = "2006-01-02"

// Date is the day to show for the post: PostDate, or else the day it was
// made. It has no time of day (it's midnight UTC), and PostDate is the same
// day in every time zone.
func (p Post) Date() time.Time {
	if d, err := time.Parse(dayFormat, p.PostDate); err == nil {
		return d
	}
	y, m, d := p.CreatedAt.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// newestFirst puts posts in the order lists have: by Date. Posts of the same
// day stay in the order they're in, so a query sorts by created_at first. It
// isn't done in SQL because the day a post was made depends on the time zone
// its created_at is read in, which differs between the two databases.
func newestFirst(posts []Post) {
	slices.SortStableFunc(posts, func(a, b Post) int { return b.Date().Compare(a.Date()) })
}

// checkDate is s as posts.post_date has it. "" is no date.
func checkDate(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if _, err := time.Parse(dayFormat, s); err != nil || s < MinPostDate {
		return "", invalid("the date %q isn't one ntx can use: write it like 2026-12-31, with a year from 1000", s)
	}
	return s, nil
}

var spaces = regexp.MustCompile(` {2,}`)

// cleanSummary makes one line of s, or refuses it if it's too long. Line
// breaks and other control characters become spaces. If there's nothing to
// see in it, like a pasted zero-width space, it's no summary.
func cleanSummary(s string) (string, error) {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	if !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) }) {
		return "", nil
	}
	if n := utf8.RuneCountInString(s); n > MaxSummary {
		return "", invalid("the summary is too long: at most %d characters, and this one has %d", MaxSummary, n)
	}
	return s, nil
}

// checkLabels is p's date and summary as they are stored.
func checkLabels(p *Post) (date, summary string, err error) {
	if date, err = checkDate(p.PostDate); err != nil {
		return "", "", err
	}
	summary, err = cleanSummary(p.Summary)
	return date, summary, err
}
