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
