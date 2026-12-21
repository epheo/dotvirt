// Package forge talks to a Forgejo (Gitea-compatible) server to open and query
// pull requests. Only the small REST surface dotvirt needs is implemented, over
// plain net/http - no SDK.
package forge

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Client is a Forgejo API client scoped to one repository of its Factory's forge.
type Client struct {
	f     *Factory
	owner string
	repo  string
}

// TokenSource yields the CURRENT forge token on each call. Resolving per-call
// (rather than capturing a string once) lets a re-minted/rotated token - written
// to a mounted secret file by the operator - take effect without a process
// restart. StaticToken wraps a fixed value (BYO/dev); FileToken reads a mounted
// secret key on each call.
type TokenSource func() string

// StaticToken is a TokenSource that always returns tok (a fixed credential).
func StaticToken(tok string) TokenSource { return func() string { return tok } }

// FileToken is a TokenSource reading path on each call - the projected-secret
// volume the operator mounts. kubelet updates that file in place on rotation, so
// each forge call picks up the current token. A read error yields "" (the caller
// then behaves as unconfigured/unauthenticated rather than using a stale value).
func FileToken(path string) TokenSource {
	return func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
}

// Factory builds per-project Clients: in multi-tenant mode the PR target (owner +
// repo) varies per project, derived from that project's git repo URL, but the
// forge endpoint + token are shared. Returns nil if the forge isn't configured.
type Factory struct {
	baseURL string
	webURL  string // where browsers open its pages; baseURL unless WithWebURL
	tokenFn TokenSource
	http    *http.Client
}

// NewFactory builds a Factory over the shared forge endpoint. tokenFn is
// resolved per request, so a rotated token takes effect without a restart;
// caFile is an optional PEM bundle for a forge behind the cluster's ingress
// CA, and insecure skips verification instead (dev). Returns nil when the base
// URL is unset (forge disabled) so callers degrade to push-only; a tokenFn that
// currently yields "" still builds a Factory (the token may appear once the
// mounted secret is written).
func NewFactory(baseURL string, tokenFn TokenSource, insecure bool, caFile string) *Factory {
	if baseURL == "" || tokenFn == nil {
		return nil
	}
	base := strings.TrimRight(baseURL, "/")
	return &Factory{
		baseURL: base,
		webURL:  base,
		tokenFn: tokenFn,
		http:    httpClient(insecure, caFile),
	}
}

// WithWebURL sets the base browsers open the forge's pages at - pull requests,
// compare pages, repositories - when it is not the API's: a forge the API
// reaches in-cluster, or one a provider's app fronts on the same paths. Empty
// keeps the API's base.
func (f *Factory) WithWebURL(webURL string) *Factory {
	if u := strings.TrimRight(strings.TrimSpace(webURL), "/"); f != nil && u != "" {
		f.webURL = u
	}
	return f
}

// As is a copy of f whose every call carries token instead of f's own: one
// request's caller, for a write the forge must see as theirs. f is unchanged,
// and the copy shares its base, its web base and its HTTP client.
func (f *Factory) As(token string) *Factory {
	if f == nil {
		return nil
	}
	as := *f
	as.tokenFn = StaticToken(token)
	return &as
}

// RepoPage is the browser URL of the repo at repoURL: its page under the web
// base when this forge serves it, else repoURL as written.
func (f *Factory) RepoPage(repoURL string) string {
	if c := f.For(repoURL); c != nil && f.SameForge(repoURL) {
		return fmt.Sprintf("%s/%s/%s", f.webURL, c.owner, c.repo)
	}
	return repoURL
}

// RepoKey is the NormalizeRepoURL key of this forge's repo that repoURL names,
// at whatever host it is written: a forge names its repos at its ROOT_URL in
// webhook payloads, the web base or a public host, while dotvirt keys them by
// the URL it clones from. Only for a URL known to be this forge's, as a signed
// delivery's is. One that names no owner/repo keys as written.
func (f *Factory) RepoKey(repoURL string) string {
	c := f.For(repoURL)
	if c == nil {
		return NormalizeRepoURL(repoURL)
	}
	return NormalizeRepoURL(f.baseURL + "/" + c.owner + "/" + c.repo)
}

// PullPage is the browser URL of pull request number of the repo at repoURL,
// "" without a forge.
func (f *Factory) PullPage(repoURL string, number int) string {
	return f.For(repoURL).PullURL(number)
}

// For returns a Client targeting the repo identified by repoURL (e.g.
// https://forge/owner/repo.git -> owner/repo). Returns nil if the owner/repo can't
// be parsed, so the caller degrades to a compare link.
//
// Only the owner/repo is taken from the URL; every call goes to THIS forge. That is
// right for dotvirt's own repos, which is all the write paths ever touch. A caller that
// would read a negative answer as fact must ask SameForge first.
func (f *Factory) For(repoURL string) *Client {
	if f == nil {
		return nil
	}
	owner, repo, ok := ownerRepo(repoURL)
	if !ok {
		return nil
	}
	return &Client{f: f, owner: owner, repo: repo}
}

// SameForge reports whether repoURL names a repo this forge actually serves. For
// discards the URL's host, so without this a repo hosted elsewhere would be looked up
// by path on this forge and its 404 read as "the repo is gone". A URL with no host
// carries no other claim, so it counts as this forge's.
func (f *Factory) SameForge(repoURL string) bool {
	if f == nil {
		return false
	}
	host := parseURL(repoURL).host
	return host == "" || host == parseURL(f.baseURL).host
}

func httpClient(insecure bool, caFile string) *http.Client {
	hc := &http.Client{Timeout: 15 * time.Second, CheckRedirect: SameOrigin}
	if insecure {
		hc.Transport = TLSTransport(&tls.Config{InsecureSkipVerify: true}) // #nosec G402 - dev flag
		return hc
	}
	if caFile != "" {
		if pool := RootCAs("forge", caFile); pool != nil {
			hc.Transport = TLSTransport(&tls.Config{RootCAs: pool})
		}
	}
	return hc
}

// maxRedirects is net/http's own limit.
const maxRedirects = 10

// SameOrigin is a CheckRedirect refusing a redirect off the origin (scheme,
// host and port) the request was first sent to, before anything goes there:
// a forge token rides every request, and net/http would carry it on to a
// subdomain. One change is followed: http on port 80 upgraded to https on
// 443 of the same host, which the token already reached in the clear, so a
// forge configured with http:// keeps working.
func SameOrigin(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	from, to := origin(via[0].URL), origin(req.URL)
	host := strings.ToLower(via[0].URL.Hostname())
	upgrade := from == "http://"+net.JoinHostPort(host, "80") && to == "https://"+net.JoinHostPort(host, "443")
	if from != to && !upgrade {
		return fmt.Errorf("refused a redirect from %s to another origin, %s", from, to)
	}
	return nil
}

// origin is u's scheme://host:port, the port spelled out when u leaves it to
// the scheme.
func origin(u *url.URL) string {
	scheme, port := strings.ToLower(u.Scheme), u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	return scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// TLSTransport is the default transport with tlsCfg. A bare Transport would
// drop HTTPS_PROXY and the dial/TLS/idle timeouts, and hang on a dead remote.
func TLSTransport(tlsCfg *tls.Config) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = tlsCfg
	return t
}

// RootCAs returns a pool holding caFile's certificates, or nil when the file is
// unreadable or holds none (logged under component). One tolerance rule for
// every optional CA bundle dotvirt mounts: a bad or lagging bundle keeps the
// caller on the system trust pool, so a missing CA mount degrades to a legible
// TLS error, never a crash.
func RootCAs(component, caFile string) *x509.CertPool {
	pem, err := os.ReadFile(caFile)
	if err != nil {
		log.Printf("%s: CA %s unreadable (%v); staying on the system trust pool", component, caFile, err)
		return nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		log.Printf("%s: CA %s holds no certificates; staying on the system trust pool", component, caFile)
		return nil
	}
	return pool
}

// EnsureRepo creates the client's repo if it doesn't already exist - under its
// owner organization, auto-initialised so a `main` branch exists for Argo to sync.
// Idempotent; created=true only when it had to create it. This is the one
// imperative bootstrap step a declarative installer can't do (a forge API call, not
// a kubectl apply); the installer operator uses it for the platform repo. The owner
// is expected to be an organization.
func (c *Client) EnsureRepo() (created bool, err error) {
	exists, err := c.exists(fmt.Sprintf("/api/v1/repos/%s/%s", c.owner, c.repo))
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	payload := map[string]any{
		"name":           c.repo,
		"auto_init":      true,
		"default_branch": "main",
		// A public repo is readable by anyone who reaches the forge, past every
		// grant it holds: one tenant's manifests would be every visitor's.
		"private": true,
	}
	if err := c.do("POST", fmt.Sprintf("/api/v1/orgs/%s/repos", c.owner), payload, nil); err != nil {
		return false, err
	}
	return true, nil
}

// orgRepoPage is the page an organization's repo listing asks for.
const orgRepoPage = 50

// PrivatizeOrgRepos makes every public repo of the client's owner organization
// private. It reports the repos it changed and those whose change failed, each
// failure leaving the rest to run; err is a failed listing, which ends it.
// Pages run until the forge's X-Total-Count is reached or a page comes back
// empty.
func (c *Client) PrivatizeOrgRepos() (changed int, failed map[string]error, err error) {
	seen := 0
	for page := 1; ; page++ {
		var repos []struct {
			Name    string `json:"name"`
			Private bool   `json:"private"`
		}
		path := fmt.Sprintf("/api/v1/orgs/%s/repos?limit=%d&page=%d", c.owner, orgRepoPage, page)
		header, err := c.doRead("GET", path, nil, &repos)
		if err != nil {
			return changed, failed, err
		}
		for _, r := range repos {
			if r.Private {
				continue
			}
			if err := c.do("PATCH", fmt.Sprintf("/api/v1/repos/%s/%s", c.owner, r.Name), map[string]any{"private": true}, nil); err != nil {
				if failed == nil {
					failed = map[string]error{}
				}
				failed[r.Name] = err
				continue
			}
			changed++
		}
		seen += len(repos)
		total, terr := strconv.Atoi(header.Get("X-Total-Count"))
		if len(repos) == 0 || terr == nil && seen >= total {
			return changed, failed, nil
		}
	}
}

// Owner is the organization or user the client's repo lives under.
func (c *Client) Owner() string { return c.owner }

// FullName is the client's repo as the forge names it: owner/repo.
func (c *Client) FullName() string { return c.owner + "/" + c.repo }

// CloneURL is the client's repo as git reaches it under the factory's base,
// the one address the factory's token is sent to, whatever host the repo
// URL it came from named.
func (c *Client) CloneURL() string {
	return fmt.Sprintf("%s/%s/%s.git", c.f.baseURL, c.owner, c.repo)
}

// CanPush reports whether the factory's token may push to the client's repo.
// A repo the token cannot see is false: the forge answers 404 for a private
// repo to anyone without access to it.
func (c *Client) CanPush() (bool, error) {
	var repo struct {
		Permissions struct {
			Push bool `json:"push"`
		} `json:"permissions"`
	}
	err := c.do("GET", c.repoPath(""), nil, &repo)
	var se *StatusError
	if errors.As(err, &se) && se.Status == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return repo.Permissions.Push, nil
}

// RepoExists reports whether the client's repo is present on the forge, so a caller
// can tell a dotvirt.io/repo annotation that still resolves from one the forge has
// lost. An error means unreachable, never absent.
func (c *Client) RepoExists() (bool, error) {
	return c.exists(fmt.Sprintf("/api/v1/repos/%s/%s", c.owner, c.repo))
}

// OrgExists reports whether the client's owner is an organization of the forge,
// where alone EnsureRepo creates. A user account is not one.
func (c *Client) OrgExists() (bool, error) {
	return c.exists("/api/v1/orgs/" + c.owner)
}

// EnsureOrg creates the client's owner organization if it doesn't exist (idempotent).
// Used to bootstrap a managed Forgejo's owner org (repos live under the org so a
// single org webhook can cover them all).
func (c *Client) EnsureOrg() error {
	exists, err := c.OrgExists()
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	return c.do("POST", "/api/v1/orgs", map[string]string{"username": c.owner}, nil)
}

// exists reports whether a GET on path returns 2xx (true) or 404 (false); any other
// status is an error. Separate from do() because do() treats every non-2xx as error.
func (c *Client) exists(path string) (bool, error) {
	status, _, err := c.f.call("GET", path, c.f.auth(), nil)
	if err != nil {
		return false, err
	}
	switch {
	case status == http.StatusNotFound:
		return false, nil
	case ok2xx(status):
		return true, nil
	default:
		return false, &StatusError{Method: "GET", Path: path, Status: status}
	}
}

func (c *Client) repoPath(suffix string) string {
	return fmt.Sprintf("/api/v1/repos/%s/%s%s", c.owner, c.repo, suffix)
}

// do performs one repo API call as the forge token: any non-2xx is an error
// carrying the status and the forge's own message, a 2xx body decodes into out.
func (c *Client) do(method, path string, body, out any) error {
	_, err := c.doRead(method, path, body, out)
	return err
}

// StatusError is a forge answer outside 2xx, so a caller can tell a missing
// repo (404) from an outage. Status alone is safe to show anyone; Error()
// carries the forge's API path and its own message, for logs only.
type StatusError struct {
	Method, Path string
	Status       int
	Message      string
}

func (e *StatusError) Error() string {
	s := fmt.Sprintf("forge %s %s: %s", e.Method, e.Path, statusText(e.Status))
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// doRead is do returning the response headers.
func (c *Client) doRead(method, path string, body, out any) (http.Header, error) {
	status, header, data, err := c.f.exchange(method, path, c.f.auth(), body)
	if err != nil {
		return nil, err
	}
	if !ok2xx(status) {
		return nil, &StatusError{Method: method, Path: path, Status: status, Message: strings.TrimSpace(string(data))}
	}
	if out != nil && len(data) > 0 {
		return header, json.Unmarshal(data, out)
	}
	return header, nil
}

// authMode is how one request authenticates: the forge token (the runtime's
// calls), a caller-supplied token (a validation probe), or basic credentials
// (token administration as the forge admin).
type authMode struct {
	token          string
	user, password string
}

func tokenAuth(token string) authMode          { return authMode{token: token} }
func basicAuth(user, password string) authMode { return authMode{user: user, password: password} }

// auth is the factory's own token, read per call so a rotation takes effect.
func (f *Factory) auth() authMode { return tokenAuth(f.tokenFn()) }

// call performs one API request against the forge: body marshalled as JSON when
// set, the response body read whole. Every HTTP status comes back as status so
// each caller keeps its own rule (a 404 is "absent" to exists and an error to
// do); only a transport failure is err.
func (f *Factory) call(method, path string, a authMode, body any) (status int, data []byte, err error) {
	status, _, data, err = f.exchange(method, path, a, body)
	return status, data, err
}

// exchange is call returning the response headers too.
func (f *Factory) exchange(method, path string, a authMode, body any) (status int, header http.Header, data []byte, err error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.baseURL+path, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	if a.user != "" {
		req.SetBasicAuth(a.user, a.password)
	} else {
		req.Header.Set("Authorization", "token "+a.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := f.http.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("forge %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, _ = io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, data, nil
}

func ok2xx(status int) bool { return status >= 200 && status < 300 }

// statusText renders a status the way net/http's Response.Status does ("409
// Conflict"), which the logs and the callers' error strings rely on.
func statusText(status int) string { return fmt.Sprintf("%d %s", status, http.StatusText(status)) }
