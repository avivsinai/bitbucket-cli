package remote

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// ErrNoGitRemote indicates that the repository does not contain a Bitbucket
// remote we can infer defaults from.
var ErrNoGitRemote = errors.New("no Bitbucket git remote found")

// Locator represents a repository identifier derived from a git remote.
type Locator struct {
	// Host includes the port of an http(s) remote when it is not the default.
	// An SSH port is left out, because it says nothing about the web address.
	Host       string
	Kind       string // dc | cloud
	Workspace  string
	ProjectKey string
	RepoSlug   string
	// RemoteHost is the host as written in the git remote when SSH alias
	// resolution replaced it in Host; empty otherwise.
	RemoteHost string
}

// Remote is a named git remote with its distinct fetch and push URLs.
type Remote struct {
	Name string
	URLs []string
}

// Find returns the name and locator of the first remote that match accepts, or
// ErrNoGitRemote. It parses no further than that remote, because parsing an SSH
// URL can start `ssh -G`.
func Find(remotes []Remote, match func(Locator) bool) (string, Locator, error) {
	for _, r := range remotes {
		for _, raw := range r.URLs {
			if loc, err := ParseRemoteLocator(raw); err == nil && match(loc) {
				return r.Name, loc, nil
			}
		}
	}
	return "", Locator{}, ErrNoGitRemote
}

// ListRemotes returns the remotes that `git remote -v` reports: origin, then
// upstream, then the others by name.
func ListRemotes(repoPath string) ([]Remote, error) {
	args := []string{"remote", "-v"}
	if repoPath != "." && repoPath != "" {
		args = append([]string{"-C", repoPath}, args...)
	} else {
		args = append([]string{"-C", "."}, args...)
	}

	// Add timeout to prevent hanging on corrupted repos or network mounts
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")

	out, err := cmd.CombinedOutput()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("git executable not found: %w", err)
		}
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("git remote -v timed out after 30s")
		}
		if message := strings.TrimSpace(string(out)); message != "" {
			return nil, fmt.Errorf("git remote -v: %s", message)
		}
		return nil, fmt.Errorf("git remote -v: %w", err)
	}

	lines := strings.Split(string(out), "\n")
	var remotes []Remote

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}

		name := fields[0]
		u := fields[1]

		i := slices.IndexFunc(remotes, func(r Remote) bool { return r.Name == name })
		if i == -1 {
			i = len(remotes)
			remotes = append(remotes, Remote{Name: name})
		}
		if !slices.Contains(remotes[i].URLs, u) {
			remotes[i].URLs = append(remotes[i].URLs, u)
		}
	}

	slices.SortFunc(remotes, func(a, b Remote) int {
		return cmp.Or(cmp.Compare(rank(a.Name), rank(b.Name)), cmp.Compare(a.Name, b.Name))
	})
	return remotes, nil
}

func rank(name string) int {
	switch name {
	case "origin":
		return 0
	case "upstream":
		return 1
	default:
		return 2
	}
}

// ParseLocator parses a git remote URL into a Locator containing the host,
// kind, and repository identifiers.
func ParseLocator(raw string) (Locator, error) {
	return parseLocator(raw, nil)
}

// ParseRemoteLocator is like ParseLocator but first resolves SSH host aliases
// through the user's OpenSSH configuration (`ssh -G`), so a remote such as
// git@work.bitbucket.org:team/repo.git maps to the host git actually reaches.
// Use it for URLs read from git remotes; arguments typed by the user should
// keep going through ParseLocator.
func ParseRemoteLocator(raw string) (Locator, error) {
	return parseLocator(raw, resolveSSHHost)
}

func parseLocator(raw string, resolveSSH func(string) string) (Locator, error) {
	host, segments, isSSH, err := dissectRemote(raw)
	if err != nil {
		return Locator{}, err
	}
	remoteHost := ""
	if isSSH && resolveSSH != nil {
		if resolved := resolveSSH(host); resolved != host {
			remoteHost, host = host, resolved
		}
	}
	// Bitbucket Cloud serves SSH from ssh.bitbucket.org as of 12 Nov 2026.
	if host == "ssh.bitbucket.org" {
		host = "bitbucket.org"
	}
	if host == "" {
		return Locator{}, fmt.Errorf("remote %q has no host", raw)
	}
	if len(segments) < 2 {
		return Locator{}, fmt.Errorf("remote %q missing repository segments", raw)
	}

	loc := Locator{
		Host:       host,
		RemoteHost: remoteHost,
	}

	if host == "bitbucket.org" {
		if segments[0] == "" || segments[1] == "" {
			return Locator{}, fmt.Errorf("unable to parse Bitbucket Cloud remote %q", raw)
		}
		loc.Kind = "cloud"
		loc.Workspace = segments[0]
		loc.RepoSlug = segments[1]
		return loc, nil
	}

	project, repo := extractDCProjectRepo(segments)
	if project == "" || repo == "" {
		return Locator{}, fmt.Errorf("unable to parse Bitbucket Data Center remote %q", raw)
	}

	loc.Kind = "dc"
	loc.ProjectKey = strings.ToUpper(project)
	loc.RepoSlug = repo
	return loc, nil
}

// dissectRemote splits a remote URL into host and path segments and reports
// whether git reaches it over SSH (scp-like syntax or an ssh:// scheme).
func dissectRemote(raw string) (string, []string, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil, false, fmt.Errorf("empty remote URL")
	}

	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", nil, false, fmt.Errorf("parse remote: %w", err)
		}
		host := hostWithoutPort(u.Host)
		scheme, port := strings.ToLower(u.Scheme), u.Port()
		if host != "" && port != "" && (scheme == "https" && port != "443" || scheme == "http" && port != "80") {
			host = strings.ToLower(u.Host)
		}
		path := cleanPath(u.Path)
		segments := splitSegments(path)
		isSSH := false
		switch scheme {
		case "ssh", "git+ssh", "ssh+git":
			isSSH = true
		}
		return host, segments, isSSH, nil
	}

	colon := strings.Index(raw, ":")
	if colon == -1 {
		return "", nil, false, fmt.Errorf("invalid remote URL %q", raw)
	}
	hostPart := raw[:colon]
	pathPart := raw[colon+1:]

	if at := strings.LastIndex(hostPart, "@"); at != -1 {
		hostPart = hostPart[at+1:]
	}

	host := hostWithoutPort(hostPart)
	segments := splitSegments(pathPart)
	return host, segments, true, nil
}

// sshHostnameLookup returns the HostName OpenSSH would connect to for host.
// It is a variable so tests can avoid depending on the local ssh setup.
var sshHostnameLookup = lookupSSHHostname

var (
	sshHostCache   sync.Map
	sshHostPattern = regexp.MustCompile(`^[a-z0-9_][a-z0-9._-]*$`)
)

// resolveSSHHost maps an SSH host alias to its configured HostName. Lookups
// are cached per process; on any failure the host is returned unchanged.
func resolveSSHHost(host string) string {
	if host == "" || host == "bitbucket.org" || !sshHostPattern.MatchString(host) {
		return host
	}
	if cached, ok := sshHostCache.Load(host); ok {
		return cached.(string)
	}
	resolved := host
	if name, err := sshHostnameLookup(host); err == nil {
		if name = hostWithoutPort(name); name != "" {
			resolved = name
		}
	}
	sshHostCache.Store(host, resolved)
	return resolved
}

func lookupSSHHostname(host string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "ssh", "-G", "--", host).Output()
	if err != nil {
		return "", fmt.Errorf("ssh -G %s: %w", host, err)
	}
	return parseSSHHostname(host, string(out))
}

func parseSSHHostname(host, output string) (string, error) {
	for _, line := range strings.Split(output, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "hostname "); ok {
			return strings.TrimSpace(name), nil
		}
	}
	return "", fmt.Errorf("ssh -G %s: no hostname in output", host)
}

func cleanPath(path string) string {
	path = strings.TrimSpace(path)
	path = strings.TrimPrefix(path, "/")
	if idx := strings.Index(path, "?"); idx != -1 {
		path = path[:idx]
	}
	if idx := strings.Index(path, "#"); idx != -1 {
		path = path[:idx]
	}
	path = strings.TrimSuffix(path, "/")
	return path
}

func splitSegments(path string) []string {
	rawSegments := strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
	var segments []string
	for _, seg := range rawSegments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		segments = append(segments, seg)
	}
	if len(segments) == 0 {
		return segments
	}

	last := segments[len(segments)-1]
	last = strings.TrimSuffix(last, ".git")
	segments[len(segments)-1] = last
	return segments
}

func extractDCProjectRepo(segments []string) (string, string) {
	// The marker is not always the first segment: a server can live under a
	// context path such as /bitbucket.
	for i, seg := range segments {
		if strings.EqualFold(seg, "projects") && len(segments) >= i+4 && strings.EqualFold(segments[i+2], "repos") {
			return segments[i+1], segments[i+3]
		}
		if strings.EqualFold(seg, "scm") && len(segments) >= i+3 {
			return segments[i+1], segments[i+2]
		}
	}
	if len(segments) >= 2 {
		return segments[0], segments[1]
	}
	return "", ""
}

func hostWithoutPort(host string) string {
	host = strings.TrimSpace(host)
	host = strings.Trim(host, "[]")
	if host == "" {
		return host
	}
	if strings.Contains(host, ":") {
		if parsed, _, err := net.SplitHostPort(host); err == nil {
			host = parsed
		}
	}
	return strings.ToLower(host)
}
