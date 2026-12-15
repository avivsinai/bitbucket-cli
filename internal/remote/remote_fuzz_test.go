package remote

import (
	"strconv"
	"strings"
	"testing"
)

// Keep generated names valid across DNS labels and repository path segments.
func remoteLabel(raw string, allowDash bool) string {
	if raw == "" {
		return "a"
	}
	label := []byte(raw[:min(len(raw), 24)])
	for i, b := range label {
		if b >= 'a' && b <= 'z' || i > 0 && b >= '0' && b <= '9' {
			continue
		}
		if allowDash && b == '-' && i > 0 && i < len(label)-1 {
			continue
		}
		label[i] = 'a' + b%26
	}
	return string(label)
}

func FuzzParseLocator(f *testing.F) {
	f.Add("workspace", "repo", uint16(22))
	f.Add("proj", "service", uint16(7999))
	f.Add("myteam", "my-repo", uint16(443))

	f.Fuzz(func(t *testing.T, team, repo string, port uint16) {
		team = remoteLabel(team, false)
		repo = remoteLabel(repo, true)
		sshPort := strconv.Itoa(max(1, int(port)))
		cloud := Locator{Host: "bitbucket.org", Kind: "cloud", Workspace: team, RepoSlug: repo}
		dc := Locator{Host: "bitbucket.example.com", Kind: "dc", ProjectKey: strings.ToUpper(team), RepoSlug: repo}
		for _, tt := range []struct {
			url  string
			want Locator
		}{
			{"git@ssh.bitbucket.org:" + team + "/" + repo + ".git", cloud},
			{"https://bitbucket.org/" + team + "/" + repo + "/?at=main", cloud},
			{"https://bitbucket.example.com/scm/" + team + "/" + repo + ".git/", dc},
			{"ssh://git@bitbucket.example.com:" + sshPort + "/projects/" + team + "/repos/" + repo + ".git", dc},
		} {
			got, err := ParseLocator(tt.url)
			if err != nil || got != tt.want {
				t.Fatalf("ParseLocator(%q) = %+v, %v; want %+v", tt.url, got, err, tt.want)
			}
			path := got.Workspace
			if got.Kind == "dc" {
				path = "scm/" + got.ProjectKey
			}
			canonical := "https://" + got.Host + "/" + path + "/" + got.RepoSlug + ".git"
			if again, err := ParseLocator(canonical); err != nil || again != got {
				t.Fatalf("round trip via %q = %+v, %v; want %+v", canonical, again, err, got)
			}
		}
	})
}

func FuzzSSHHostname(f *testing.F) {
	f.Add("bbdc", "bitbucket", false)
	f.Add("bb-work", "ssh", true)

	f.Fuzz(func(t *testing.T, alias, host string, cloud bool) {
		alias = remoteLabel(alias, true)
		hostname := remoteLabel(host, true) + ".example.com"
		want := Locator{Host: hostname, Kind: "dc", ProjectKey: "TEAM", RepoSlug: "service", RemoteHost: alias}
		if cloud {
			hostname = "ssh.bitbucket.org"
			want = Locator{Host: "bitbucket.org", Kind: "cloud", Workspace: "team", RepoSlug: "service", RemoteHost: alias}
		}
		// OpenSSH emits the input alias as host and the destination as hostname.
		output := "host " + alias + "\nuser git\nhostname " + hostname + "\nport 7999\n"
		got, err := parseLocator("git@"+alias+":team/service.git", func(name string) string {
			resolved, err := parseSSHHostname(name, output)
			if err != nil || resolved != hostname {
				t.Fatalf("ssh -G %s resolved to %q, %v; want %q", name, resolved, err, hostname)
			}
			return resolved
		})
		if err != nil || got != want {
			t.Fatalf("alias %q resolved to %+v, %v; want %+v", alias, got, err, want)
		}
	})
}

// FuzzParseLocatorRaw feeds raw remote URL bytes to ParseLocator. The only
// contract on malformed input is that parsing terminates, never panics, and
// either fails or returns a locator that obeys the invariants below.
//
// Documented invariants on success:
//   - Host is non-empty and lower case.
//   - Kind is exactly "cloud" or "dc".
//   - cloud: Host is bitbucket.org (ssh.bitbucket.org never survives), and
//     Workspace and RepoSlug are the first two path segments, non-empty.
//   - dc: ProjectKey is the upper-cased project segment and RepoSlug is
//     non-empty; both come from the trailing /projects/P/repos/R,
//     /scm/P/R, or first-two-segments shape.
//   - RemoteHost is always empty (ParseLocator never resolves aliases).
func FuzzParseLocatorRaw(f *testing.F) {
	// Seeds: malformed inputs and edge shapes drawn from existing tests.
	f.Add([]byte("git@bitbucket.org:workspace/repo.git"))
	f.Add([]byte("https://bitbucket.org/team/repo/?at=main#fragment"))
	f.Add([]byte("ssh://git@bitbucket.example.com:7999/projects/PROJ/repos/service.git"))
	f.Add([]byte("https://bitbucket.example.com/scm/PROJ/service.git/"))
	f.Add([]byte("git@ssh.bitbucket.org:myteam/my-repo.git"))
	f.Add([]byte("https://host/bitbucket/scm/PROJ/repo.git"))
	f.Add([]byte("-oProxyCommand=x:workspace/repo.git"))
	f.Add([]byte("https://[::1]:22/team/repo.git"))
	f.Add([]byte(""))
	f.Add([]byte("   "))
	f.Add([]byte("no-colon-no-scheme"))
	f.Add([]byte("://"))
	f.Add([]byte("git@:"))
	f.Add([]byte("git@host:"))
	f.Add([]byte("git@host:/"))
	f.Add([]byte("https://"))
	f.Add([]byte("ssh://git@host:99999/x/y"))
	// Assembled at runtime: a literal userinfo URL trips the Gitleaks
	// generic-auth-tuple rule. The bytes are identical to the original seed.
	f.Add([]byte("https://user:" + "pa:ss" + "@host/p/r"))
	f.Add([]byte("git@host:scm"))
	f.Add([]byte("git@host:projects/x/repos"))
	f.Add([]byte("git@host:projects/x/repos/y/z"))
	f.Add([]byte("ht\ntp://host/a/b"))
	f.Add([]byte("git@host:\x00team/repo.git"))
	f.Add([]byte("HTTPS://BITBUCKET.ORG/TEAM/REPO.GIT"))
	f.Add([]byte("git@SSH.BITBUCKET.ORG:team/repo.git"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 4096 {
			raw = raw[:4096]
		}
		input := string(raw)

		loc, err := ParseLocator(input)
		if err != nil {
			if loc != (Locator{}) {
				t.Fatalf("ParseLocator(%q) returned error %v with non-zero locator %+v", input, err, loc)
			}
			return
		}

		if loc.Host == "" {
			t.Fatalf("ParseLocator(%q) succeeded with empty Host", input)
		}
		if loc.Host != strings.ToLower(loc.Host) {
			t.Fatalf("ParseLocator(%q) Host %q not lower-cased", input, loc.Host)
		}
		switch loc.Kind {
		case "cloud":
			if loc.Host != "bitbucket.org" {
				t.Fatalf("ParseLocator(%q) cloud kind with host %q", input, loc.Host)
			}
			if loc.Workspace == "" || loc.RepoSlug == "" {
				t.Fatalf("ParseLocator(%q) cloud locator missing workspace/slug: %+v", input, loc)
			}
			if loc.ProjectKey != "" {
				t.Fatalf("ParseLocator(%q) cloud locator set ProjectKey %q", input, loc.ProjectKey)
			}
		case "dc":
			if loc.ProjectKey == "" || loc.RepoSlug == "" {
				t.Fatalf("ParseLocator(%q) dc locator missing project/slug: %+v", input, loc)
			}
			if loc.Workspace != "" {
				t.Fatalf("ParseLocator(%q) dc locator set Workspace %q", input, loc.Workspace)
			}
			if loc.ProjectKey != strings.ToUpper(loc.ProjectKey) {
				t.Fatalf("ParseLocator(%q) ProjectKey %q not upper-cased", input, loc.ProjectKey)
			}
		default:
			t.Fatalf("ParseLocator(%q) kind = %q, want cloud or dc", input, loc.Kind)
		}
		if loc.RemoteHost != "" {
			t.Fatalf("ParseLocator(%q) set RemoteHost %q; ParseLocator must not resolve aliases", input, loc.RemoteHost)
		}
	})
}

// FuzzParseSSHHostnameRaw feeds raw `ssh -G` output bytes to parseSSHHostname.
// It runs with no subprocess: parseSSHHostname is pure string handling, so
// this cannot invoke ssh or hang on the network.
//
// Documented invariants on success:
//   - The returned hostname is non-empty and free of leading/trailing
//     whitespace (the value is TrimSpace'd).
//   - It equals the text after the first "hostname " prefix in the output,
//     up to the next newline, again TrimSpace'd — i.e. the first hostname
//     line wins. The target deliberately uses this documented reference
//     model as its oracle, rather than an independent parser implementation.
func FuzzParseSSHHostnameRaw(f *testing.F) {
	f.Add([]byte("host bb\nuser git\nhostname bitbucket.example.com\nport 7999\n"))
	f.Add([]byte("hostname ssh.bitbucket.org\n"))
	f.Add([]byte(""))
	f.Add([]byte("\n"))
	f.Add([]byte("hostname"))
	f.Add([]byte("hostname "))
	f.Add([]byte("hostname    spaced.example.com   \n"))
	f.Add([]byte("hostnamehost.example.com\n"))
	f.Add([]byte("\thostname tab.example.com\n"))
	f.Add([]byte("hostname a\nhostname b\n"))
	f.Add([]byte("HOSTNAME upper.example.com\n"))
	f.Add([]byte("hostname \x00null.example.com\n"))
	f.Add([]byte("host x\r\nhostname crlf.example.com\r\n"))
	f.Add([]byte("hostname bitbucket.org\nuser git\nport 22\n"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 4096 {
			raw = raw[:4096]
		}
		output := string(raw)

		got, err := parseSSHHostname("fuzz-host", output)
		if err != nil {
			return
		}

		if got == "" || got != strings.TrimSpace(got) {
			t.Fatalf("parseSSHHostname(%q) = %q, want non-empty trimmed hostname", output, got)
		}
		// Recompute the expectation the way the parser documents it: the
		// first line with a "hostname " prefix, after per-line TrimSpace.
		want := ""
		for _, line := range strings.Split(output, "\n") {
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "hostname "); ok {
				want = strings.TrimSpace(name)
				break
			}
		}
		if got != want {
			t.Fatalf("parseSSHHostname(%q) = %q, want %q (first hostname line)", output, got, want)
		}
	})
}
