// Package validate holds the naming rules shared by config, the site store
// and themes: site keys and theme names, hostnames, and section/page slugs.
package validate

import (
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
)

// keyRe: a key names a directory (a site's `ntx generate` output, a theme
// folder), so it must be one lowercase path segment -- no traversal, no
// separators, and no two names that collide on a case-insensitive
// filesystem.
var keyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Key validates a site key or a theme name.
func Key(s string) error {
	if !keyRe.MatchString(s) {
		return fmt.Errorf("%q must be lowercase letters, digits, '-' or '_', starting with a letter or digit", s)
	}
	return nil
}

// Hostname requires a bare hostname. Routing compares it against the
// request's Host header with any port stripped, so a scheme, port or path
// would make the site unreachable.
func Hostname(h string) error {
	switch {
	case h == "":
		return fmt.Errorf("hostname must be set")
	case strings.Contains(h, "://"):
		return fmt.Errorf("hostname %q must be a bare hostname, without a scheme (e.g. \"example.com\")", h)
	case strings.ContainsAny(h, "/ \t\r\n"):
		return fmt.Errorf("hostname %q must be a bare hostname, without a path or whitespace", h)
	}
	if _, _, err := net.SplitHostPort(h); err == nil {
		return fmt.Errorf("hostname %q must be a bare hostname, without a port: the port is ignored when matching the Host header", h)
	}
	return nil
}

var segmentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Segment validates a single URL path segment used as a section or page
// slug. These end up in template names and in `ntx generate` output paths,
// so anything that could traverse ("..", "a/b") is rejected.
func Segment(s string) error {
	if !segmentRe.MatchString(s) {
		return fmt.Errorf("slug %q must be a single path segment of letters, digits, '.', '-' or '_'", s)
	}
	return nil
}

// Path validates the path a site is served under: "" for the root, or
// segments like a section slug's, each after a slash, with no slash at the
// end. It is matched against request paths as is and becomes a folder in
// `ntx generate` output. No segment can be "admin": after a move from
// /a/admin to /a, browsers would send the dead session cookie of /a/admin
// ahead of the new one to every admin page. Nor can one be "index.html",
// which would have to be a file and a folder in that output.
func Path(p string) error {
	if p == "" {
		return nil
	}
	return urlPath("path", p, "/posts")
}

// Route validates a namespace's route. The rules are a site path's, except
// that there must be one.
func Route(r string) error {
	if r == "" {
		return fmt.Errorf("route must be set, e.g. \"/projects\"")
	}
	return urlPath("route", r, "/projects")
}

func urlPath(what, p, example string) error {
	rest, ok := strings.CutPrefix(p, "/")
	segs := strings.Split(rest, "/")
	for _, seg := range segs {
		ok = ok && segmentRe.MatchString(seg)
	}
	if !ok {
		return fmt.Errorf("%s %q must look like %q: after each slash, a letter or digit, then letters, digits, '.', '-' or '_'", what, p, example)
	}
	if slices.Contains(segs, "admin") {
		return fmt.Errorf("%s %q can't contain \"admin\": that's where ntx's own admin pages are", what, p)
	}
	if slices.Contains(segs, "index.html") {
		return fmt.Errorf("%s %q can't contain \"index.html\": ntx generate writes files with that name", what, p)
	}
	return nil
}

// ReservedSectionSlugs are path prefixes the server routes itself. A
// section named after one of these would be shadowed by (or shadow) a
// built-in route.
var ReservedSectionSlugs = map[string]bool{
	"blog":   true,
	"static": true,
	"admin":  true,
	"about":  true,
	"auth":   true,
	"invite": true,
	"media":  true,
}

// OwnPage reports whether ntx has pages of its own at seg, the first
// segment below a site's path, whatever the site's settings. "blog" isn't
// one: that's the first namespace of a site without a path.
func OwnPage(seg string) bool { return seg != "blog" && ReservedSectionSlugs[seg] }

// SectionSlug rejects a section slug that is not a single plain path
// segment, or that collides with a built-in route.
func SectionSlug(slug string) error {
	if err := Segment(slug); err != nil {
		return fmt.Errorf("section %w", err)
	}
	if ReservedSectionSlugs[slug] {
		return fmt.Errorf("section slug %q is reserved for a built-in route", slug)
	}
	return nil
}

// ReservedPostSlugs are the slugs no post can have on a site with a path:
// posts sit right under it, next to ntx's own pages (/posts/admin). "about"
// is one of them only when the about page is some other post; otherwise
// /posts/about is the about post itself.
func ReservedPostSlugs(aboutSlug string) []string {
	slugs := []string{"admin", "auth", "invite", "media", "static"}
	if aboutSlug != "about" {
		slugs = append(slugs, "about")
	}
	return slugs
}

// Email checks an address that the caller has already trimmed and
// lowercased. It is deliberately loose: the provider verifies the mailbox;
// this only keeps obvious typos and junk out of the users table.
func Email(s string) error {
	switch {
	case s == "":
		return fmt.Errorf("email must be set")
	case len(s) > 254:
		return fmt.Errorf("email %q is too long", s)
	case strings.IndexFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0:
		return fmt.Errorf("email %q must not contain spaces or control characters", s)
	}
	local, domain, ok := strings.Cut(s, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") || !strings.Contains(domain, ".") ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return fmt.Errorf("%q is not an email address", s)
	}
	return nil
}
