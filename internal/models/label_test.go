package models

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func inOrder(posts []Post) string {
	var s []string
	for _, p := range posts {
		s = append(s, p.Slug)
	}
	return strings.Join(s, " ")
}

func TestPostDateAndSummary(t *testing.T) {
	ps := newTestDB(t)
	for _, tc := range []struct{ date, summary, wantDate, wantSummary string }{
		{"", "", "", ""},
		{"2019-05-02", "What it's about.", "2019-05-02", "What it's about."},
		{" 2020-02-29\n", "  one\r\ntwo\n\nthree\tfour five\x00six  ", "2020-02-29", "one two three four five six"},
		{"1000-01-01", strings.Repeat("ü", MaxSummary), "1000-01-01", strings.Repeat("ü", MaxSummary)},
		{"9999-12-31", strings.Repeat("a", MaxSummary) + "\r\n", "9999-12-31", strings.Repeat("a", MaxSummary)},
		{"", "10 km <b>&amp;</b> *not Markdown*", "", "10 km <b>&amp;</b> *not Markdown*"},
		{"", "bad \xff byte", "", "bad � byte"},
		{"", "\u200b \ufeff\u2060\u00ad", "", ""}, // nothing to see
		{"", "👩\u200d🚀", "", "👩\u200d🚀"},
		{"", strings.Repeat("🚀", MaxSummary), "", strings.Repeat("🚀", MaxSummary)},
	} {
		p := &Post{Slug: "p", Title: "P", PostDate: tc.date, Summary: tc.summary}
		if err := ps.Create(p); err != nil {
			t.Fatalf("%q, %q: %v", tc.date, tc.summary, err)
		}
		if got := mustGet(t, ps, p.ID); got.PostDate != tc.wantDate || got.Summary != tc.wantSummary {
			t.Errorf("%q, %q: stored %q, %q", tc.date, tc.summary, got.PostDate, got.Summary)
		}
		if err := ps.Delete(p.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPostDateAndSummaryRefused(t *testing.T) {
	f := newPeople(t)
	ps := NewPostStore(f.db).ForSite(f.a.ID)
	u := f.person(t, "w@x.io")
	live := livePost(t, ps, u, "live", true)
	for _, tc := range []struct{ date, summary, want string }{
		{"2019-02-29", "", "date"},
		{"2 May 2019", "", "date"},
		{"2019-5-2", "", "date"},
		{"2019-05-02T10:00", "", "date"},
		{"0019-05-02", "", "date"}, // the year typed as 19
		{"12019-05-02", "", "date"},
		{"", strings.Repeat("ü", MaxSummary+1), "200 characters"},
	} {
		edit := *mustGet(t, ps, live.ID)
		edit.PostDate, edit.Summary = tc.date, tc.summary
		edit.Tags = []string{"new"}
		_, pendErr := ps.SavePending(u.ID, &edit, edit.ContentUpdatedAt)
		for what, err := range map[string]error{
			"Create":        ps.Create(&Post{Slug: "new", Title: "N", PostDate: tc.date, Summary: tc.summary, Tags: []string{"new"}}),
			"Update":        ps.Update(&edit),
			"UpdateContent": ps.UpdateContent(&edit),
			"SavePending":   pendErr,
		} {
			if v := new(ValidationError); !errors.As(err, &v) || !strings.Contains(v.Msg, tc.want) {
				t.Errorf("%s with %q, %.20q: %v", what, tc.date, tc.summary, err)
			}
		}
	}
	if got := mustGet(t, ps, live.ID); got.PostDate != "" || got.Summary != "" {
		t.Errorf("a refused save stored %q, %q", got.PostDate, got.Summary)
	}
	if _, _, _, tags, err := ps.Stats(); err != nil || tags != 0 {
		t.Errorf("refused saves left %d tags, %v", tags, err)
	}
}

// The day that was typed is the day shown, wherever the server is. Without
// one it's the day CreatedAt is in.
func TestDateIsADay(t *testing.T) {
	local := time.Local
	t.Cleanup(func() { time.Local = local })
	ps := newTestDB(t)
	dated := &Post{Slug: "dated", Title: "D", PostDate: "2019-05-02"}
	undated := &Post{Slug: "undated", Title: "U"}
	for _, p := range []*Post{dated, undated} {
		if err := ps.Create(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, hours := range []int{-12, 0, 14} {
		time.Local = time.FixedZone("there", hours*3600)
		if got := mustGet(t, ps, dated.ID).Date(); got.Format(time.RFC3339) != "2019-05-02T00:00:00Z" {
			t.Errorf("%+d h: the date is %s", hours, got)
		}
		p := mustGet(t, ps, undated.ID)
		if got, want := p.Date().Format(time.RFC3339), p.CreatedAt.Format("2006-01-02")+"T00:00:00Z"; got != want {
			t.Errorf("%+d h: without a date it's %s, want %s", hours, got, want)
		}
	}
}

// Lists go by the date, and posts of one day stay newest made first.
func TestListsGoByDate(t *testing.T) {
	f := newPeople(t)
	ps := NewPostStore(f.db).ForSite(f.a.ID)
	u := f.person(t, "w@x.io")
	add := func(slug, date, made string) {
		t.Helper()
		p := &Post{Slug: slug, Title: slug, PostDate: date, Published: true, AuthorID: &u.ID, Tags: []string{"t"}}
		if err := ps.Create(p); err != nil {
			t.Fatal(err)
		}
		at, err := time.ParseInLocation("2006-01-02 15:04", made, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		if err := ps.db.Exec("UPDATE posts SET created_at = ? WHERE id = ?", at, p.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		all, err := ps.List(false)
		public, err2 := ps.List(true)
		mine, err3 := ps.ListByAuthor(u.ID)
		listed, err4 := ps.Listed(0, "")
		tagged, err5 := ps.Listed(0, "t")
		if err := errors.Join(err, err2, err3, err4, err5); err != nil {
			t.Fatal(err)
		}
		for i, posts := range [][]Post{all, public, mine, listed, tagged} {
			if got := inOrder(posts); got != want {
				t.Errorf("list %d is %q, want %q", i, got, want)
			}
		}
	}
	add("early", "", "2026-12-10 00:05")
	add("late", "", "2026-12-10 23:55")
	add("next", "", "2026-12-11 00:05")
	check("next late early")

	add("import1", "2015-03-01", "2026-12-12 10:00")
	add("import2", "2017-03-01", "2026-12-12 10:01")
	add("import3", "2015-03-01", "2026-12-12 10:02")
	add("noon", "2026-12-10", "2026-12-12 12:00") // made last, shown on the day of early and late
	add("ahead", "2027-01-01", "2026-12-01 10:00")
	check("ahead next noon late early import2 import3 import1")
}

// Both are content: changing one is a conflict for whoever started earlier,
// saving them as they are isn't.
func TestDateAndSummaryMoveTheVersion(t *testing.T) {
	ps := newTestDB(t)
	p := &Post{Slug: "p", Title: "P", PostDate: "2019-05-02", Summary: "One."}
	if err := ps.Create(p); err != nil {
		t.Fatal(err)
	}
	opened := mustGet(t, ps, p.ID)
	same := *opened
	same.PostDate, same.Summary = " 2019-05-02", "One.\n"
	if err := ps.UpdateContent(&same); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, ps, p.ID); !got.ContentUpdatedAt.Equal(opened.ContentUpdatedAt) {
		t.Error("saving the same date and summary moved the version")
	}
	for what, change := range map[string]func(*Post){
		"date":    func(p *Post) { p.PostDate = "2019-05-03" },
		"no date": func(p *Post) { p.PostDate = "" },
		"summary": func(p *Post) { p.Summary = "Two." },
	} {
		before := mustGet(t, ps, p.ID)
		theirs, mine := *before, *before
		change(&theirs)
		if err := ps.UpdateContent(&theirs); err != nil {
			t.Fatal(err)
		}
		if err := ps.UpdateContent(&mine); !errors.Is(err, ErrEditConflict) {
			t.Errorf("%s: an older edit got %v, want a conflict", what, err)
		}
	}
}

// If the commit itself fails, the edit keeps the version it started from.
// With one that was never stored, the next try would be a conflict with
// nobody.
func TestFailedCommitKeepsTheVersion(t *testing.T) {
	ps := newTestDB(t)
	p := &Post{Slug: "p", Title: "P"}
	if err := ps.Create(p); err != nil {
		t.Fatal(err)
	}
	// A broken reference that's only noticed at the end of the transaction.
	spoil := []string{
		"CREATE TABLE late (id BIGINT REFERENCES users(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TRIGGER late AFTER UPDATE ON posts BEGIN INSERT INTO late VALUES (-1); END",
	}
	if ps.db.Dialector.Name() == "postgres" {
		spoil = []string{
			spoil[0],
			"CREATE FUNCTION late() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN INSERT INTO late VALUES (-1); RETURN NEW; END'",
			"CREATE TRIGGER late AFTER UPDATE ON posts FOR EACH ROW EXECUTE FUNCTION late()",
		}
	}
	for _, q := range spoil {
		if err := ps.db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	edit := mustGet(t, ps, p.ID)
	opened := edit.ContentUpdatedAt
	edit.Summary = "New."
	if err := ps.UpdateContent(edit); err == nil {
		t.Fatal("the commit didn't fail")
	}
	if !edit.ContentUpdatedAt.Equal(opened) {
		t.Errorf("the edit's version moved from %v to %v", opened, edit.ContentUpdatedAt)
	}
}

func TestPendingDateAndSummary(t *testing.T) {
	f := newPeople(t)
	ps := NewPostStore(f.db).ForSite(f.a.ID)
	u := f.person(t, "w@x.io")
	p := livePost(t, ps, u, "p", true)
	pend := func(date, summary string) *Revision {
		t.Helper()
		edit := *mustGet(t, ps, p.ID)
		edit.PostDate, edit.Summary = date, summary
		if _, err := ps.SavePending(u.ID, &edit, edit.ContentUpdatedAt); err != nil {
			t.Fatal(err)
		}
		r := mustPending(t, ps, p.ID)
		if r.PostDate != date || r.Summary != summary {
			t.Fatalf("pending %q, %q; want %q, %q", r.PostDate, r.Summary, date, summary)
		}
		return r
	}
	for _, v := range [][2]string{{"2019-05-02", "One."}, {"", ""}} {
		before := mustGet(t, ps, p.ID)
		pend("2018-01-01", "Earlier.")
		r := pend(v[0], v[1])
		if got := mustGet(t, ps, p.ID); got.PostDate != before.PostDate || got.Summary != before.Summary {
			t.Errorf("pending changes showed on the post: %q, %q", got.PostDate, got.Summary)
		}
		if err := ps.PublishPending(p.ID, r.UpdatedAt, time.Time{}); err != nil {
			t.Fatal(err)
		}
		if got := mustGet(t, ps, p.ID); got.PostDate != v[0] || got.Summary != v[1] {
			t.Errorf("published %q, %q; want %q", got.PostDate, got.Summary, v)
		}
	}
	// Someone sets a date while changes wait: publishing them would undo it.
	r := pend("", "Two.")
	edit := mustGet(t, ps, p.ID)
	edit.PostDate = "2020-01-01"
	if err := ps.UpdateContent(edit); err != nil {
		t.Fatal(err)
	}
	if err := ps.PublishPending(p.ID, r.UpdatedAt, time.Time{}); !errors.Is(err, ErrStale) {
		t.Errorf("publishing over a newer date: %v, want ErrStale", err)
	}
}

func TestNewestFirstKeepsTheOrderOfADay(t *testing.T) {
	day := func(slug, date string) Post { return Post{Slug: slug, PostDate: date} }
	posts := []Post{day("a", "2020-01-01"), day("b", "2021-01-01"), day("c", "2020-01-01"), day("d", "2021-01-01"), day("e", "2020-01-01")}
	newestFirst(posts)
	if got := inOrder(posts); got != "b d a c e" {
		t.Errorf("got %s", got)
	}
	if !slices.IsSortedFunc(posts, func(a, b Post) int { return b.Date().Compare(a.Date()) }) {
		t.Error("not sorted")
	}
}
