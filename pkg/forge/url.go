// Repo-URL helpers: parsing owner/repo out of clone URLs and canonicalizing
// the forms the same repo is written in.

package forge

import (
	"fmt"
	"net/url"
	"path"
	"strings"
)

// parsed is a URL split once by net/url. origin is "scheme://[user@]host", or
// "[user@]host:" for git's scp-like form, and path what follows it, as
// written; a host-free ref ("owner/repo.git") or a string net/url refuses has
// no origin and is all path.
type parsed struct {
	origin string
	scheme string // "ssh" for the scp-like form
	host   string // lowercased; credentials dropped, since user@host and host are one forge
	path   string
}

func parseURL(raw string) parsed {
	s := strings.TrimSpace(raw)
	if userHost, rest, ok := scpLike(s); ok {
		if h, err := url.Parse("ssh://" + userHost); err == nil {
			return parsed{origin: userHost + ":", scheme: "ssh", host: strings.ToLower(h.Host), path: rest}
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return parsed{path: s}
	}
	if u.Scheme == "" {
		return parsed{path: u.Path}
	}
	origin := u.Scheme + "://"
	if u.User != nil {
		origin += u.User.String() + "@"
	}
	return parsed{origin: origin + u.Host, scheme: u.Scheme, host: strings.ToLower(u.Host), path: u.Path}
}

// scpLike splits git's [user@]host:path, which net/url refuses or misreads as
// a scheme. Git's own rule: no "://", and a colon before any slash.
func scpLike(s string) (userHost, rest string, ok bool) {
	i := strings.IndexByte(s, ':')
	if i <= 0 || strings.Contains(s, "://") || strings.ContainsRune(s[:i], '/') {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// ownerRepo extracts the owner and repo from a Forgejo/Gitea repo URL. It takes
// the last two path segments and strips a trailing ".git", so
// https://forge.example/dotvirt/team-a.git -> ("dotvirt", "team-a"). It fails
// closed (ok=false) on anything it can't parse cleanly, so the caller degrades to
// a compare link rather than building a malformed API path.
func ownerRepo(repoURL string) (owner, repo string, ok bool) {
	p := strings.TrimSuffix(strings.Trim(parseURL(repoURL).path, "/"), ".git")
	parts := strings.Split(p, "/")
	if len(parts) < 2 {
		return "", "", false
	}
	owner, repo = parts[len(parts)-2], parts[len(parts)-1]
	if owner == "" || repo == "" {
		return "", "", false
	}
	return owner, repo, true
}

// gitPorts are the transports git reaches a forge repo over, each with the
// port it implies: one repo answers on all of them.
var gitPorts = map[string]string{"https": "443", "http": "80", "ssh": "22", "git+ssh": "22", "ssh+git": "22", "git": "9418"}

// NormalizeRepoURL is the one key a repo goes by, however it is written: the
// https, http, ssh and scp-like (git@host:org/r) forms fold to
// https://host/org/r, userinfo and the transport's default port dropped,
// ".git" and slashes trimmed. A non-default port stays: it may be another
// service. The whole key is lowercased: Forgejo and GitHub resolve owner and
// repo case-insensitively, and over-matching is the safe side of the refusal
// it keys (one repo, one project). It is for equality only: clone, fetch and
// link from the URL as written. A repo reached under another host, a mirror
// or an alias, keys apart: no string rule can tell. "" for a blank input.
func NormalizeRepoURL(u string) string {
	p := parseURL(strings.ToLower(u))
	repo := keyPath(p.path)
	if p.origin == "" {
		return repo
	}
	scheme, host := p.scheme, p.host
	if port, ok := gitPorts[scheme]; ok {
		// 443 goes under any transport: the key reads as https, and a key must
		// be its own key.
		for _, drop := range []string{port, "443", ""} {
			host = strings.TrimSuffix(host, ":"+drop)
		}
		scheme = "https"
	}
	return scheme + "://" + host + repo
}

// keyPath is p rooted and clean, every trailing ".git" gone (Forgejo reserves
// repo names ending in it), and "" for the root. Rooted, a host-free key never
// reads back as scp-like.
func keyPath(p string) string {
	for {
		clean := path.Clean("/" + p)
		trimmed := strings.TrimSuffix(clean, ".git")
		if trimmed == clean {
			return strings.TrimSuffix(clean, "/")
		}
		p = trimmed
	}
}

// OwnerPrefixURL is the forge owner URL ("scheme://host/.../<owner>") of a repo
// URL - the prefix Argo longest-prefix-matches to attach one repo-credential to
// every repo under that owner, and what a sibling repo under the same owner is
// named from. Returns the input unchanged when there's no repo segment to strip.
func OwnerPrefixURL(repoURL string) string {
	u := parseURL(repoURL)
	p := strings.TrimSuffix(strings.TrimRight(u.path, "/"), ".git")
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return repoURL
	}
	return u.origin + p[:i]
}

// CompareURL is the browser URL to manually open a PR for head->base, used when
// the forge API isn't configured.
func (c *Client) CompareURL(head, base string) string {
	return fmt.Sprintf("%s/%s/%s/compare/%s...%s", c.f.webURL, c.owner, c.repo, base, head)
}

// urlPath returns the path component of a URL, or raw unchanged if it has none -
// enough to identify a webhook across a host change without binding to scheme/host/port.
func urlPath(raw string) string {
	if p := parseURL(raw).path; p != "" {
		return p
	}
	return raw
}

// PathRef: a repo URL's host-free path form ("owner/repo.git"), what annotations
// carry. The forge identity then lives only in the install config, so a host
// change re-resolves projects instead of stranding them. Relative input passes
// through.
func PathRef(repoURL string) string {
	u := parseURL(repoURL)
	if u.origin != "" && u.path == "" {
		return repoURL
	}
	return strings.TrimLeft(u.path, "/")
}

// CarriesToken reports whether a git transport to repoURL may carry the token
// of the forge at forgeURL: only to that forge's own host, and over plain http
// only when the forge itself is configured http. A repo annotation naming any
// other host, or a downgrade to http, gets an anonymous transport instead.
func CarriesToken(forgeURL, repoURL string) bool {
	f, ferr := url.Parse(strings.TrimSpace(forgeURL))
	r, rerr := url.Parse(strings.TrimSpace(repoURL))
	if ferr != nil || rerr != nil || f.Host == "" || !strings.EqualFold(r.Host, f.Host) {
		return false
	}
	switch strings.ToLower(r.Scheme) {
	case "https":
		return true
	case "http":
		return strings.EqualFold(f.Scheme, "http")
	}
	return false
}

// ResolveRef joins a relative ref onto base; absolute refs pass through.
// Empty base leaves a relative ref unresolvable: "".
func ResolveRef(base, ref string) string {
	if parseURL(ref).origin != "" {
		return ref
	}
	if base == "" {
		return ""
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(ref, "/")
}
