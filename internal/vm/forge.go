package vm

import (
	"fmt"
	"net/url"
	"strings"
)

// IsGitHubEnterpriseCloudHost reports whether host is a GitHub Enterprise Cloud
// data-residency site, <enterprise>.ghe.com. GitHub owns ghe.com, so the
// hostname identifies the service. The rule matches gh's own: gh sends GH_TOKEN
// to github.com and to subdomains of ghe.com, and to nothing else. A GitHub
// Enterprise Server on its own domain is excluded: its hostname identifies
// nothing, and gh reads GH_ENTERPRISE_TOKEN for it (see CloneTokenKey).
func IsGitHubEnterpriseCloudHost(host string) bool {
	sub, ok := strings.CutSuffix(strings.ToLower(host), ".ghe.com")
	return ok && sub != ""
}

// ResolveCloneForge identifies public forges automatically. Self-hosted GitLab
// and GitHub Enterprise Server need an explicit selection because their
// hostnames cannot identify the service.
func ResolveCloneForge(cloneURL, selection string) (string, error) {
	selection = strings.ToLower(strings.TrimSpace(selection))
	if selection != "" && selection != "auto" && selection != "github" && selection != "gitlab" {
		return "", fmt.Errorf("clone forge must be auto, github, or gitlab")
	}
	u, err := url.Parse(cloneURL)
	if err != nil {
		return "", fmt.Errorf("invalid clone URL")
	}
	host := strings.ToLower(u.Hostname())
	inferred := ""
	if host == "github.com" || IsGitHubEnterpriseCloudHost(host) {
		inferred = "github"
	}
	if host == "gitlab.com" {
		inferred = "gitlab"
	}
	if selection == "" || selection == "auto" {
		return inferred, nil
	}
	if inferred != "" && inferred != selection {
		return "", fmt.Errorf("clone forge %s does not match repository host", selection)
	}
	return selection, nil
}

// CloneTokenKey returns the conventional token name for the selected forge.
// GitHub has two, because gh does: GH_TOKEN for github.com and *.ghe.com, and
// GH_ENTERPRISE_TOKEN for a GitHub Enterprise Server. Every key except GH_TOKEN
// belongs to one self-hosted or group-specific host, so it is stored under the
// repository-parent scope and never globally (see IsScopedCloneTokenKey).
func CloneTokenKey(cloneURL, selection string) string {
	forge, err := ResolveCloneForge(cloneURL, selection)
	if err != nil {
		return ""
	}
	switch forge {
	case "github":
		// ResolveCloneForge already parsed the URL, so this cannot fail.
		u, _ := url.Parse(cloneURL)
		if host := u.Hostname(); host != "" && !strings.EqualFold(host, "github.com") && !IsGitHubEnterpriseCloudHost(host) {
			return "GH_ENTERPRISE_TOKEN"
		}
		return "GH_TOKEN"
	case "gitlab":
		return "GITLAB_TOKEN"
	}
	return ""
}

// IsScopedCloneTokenKey reports whether a clone token saved under key belongs in
// its repository-parent scope rather than in the VM-wide one.
func IsScopedCloneTokenKey(key string) bool {
	return key == "GITLAB_TOKEN" || key == "GH_ENTERPRISE_TOKEN"
}

func (c CreateConfig) validateCloneToken() error {
	forge, err := ResolveCloneForge(c.CloneURL, c.CloneForge)
	if err != nil {
		return err
	}
	if c.CloneToken == "" {
		return nil
	}
	u, err := url.Parse(c.CloneURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(c.CloneURL, "\r\n\t\\") {
		return fmt.Errorf("clone token requires an HTTPS repository URL without embedded credentials, query, or fragment")
	}
	if strings.Contains(u.Hostname(), ":") {
		return fmt.Errorf("clone token requires a DNS hostname or IPv4 address; IPv6 literal clone URLs are not supported")
	}
	if u.Port() != "" {
		return fmt.Errorf("clone token URLs must use the standard HTTPS port; explicit ports are not supported")
	}
	for _, component := range strings.Split(u.Path, "/") {
		if component == "." || component == ".." {
			return fmt.Errorf("clone URL must not contain relative path components")
		}
	}
	if len(strings.Split(strings.Trim(u.Path, "/"), "/")) < 2 {
		return fmt.Errorf("clone token requires a repository URL with a namespace and repository")
	}
	if forge == "" {
		return fmt.Errorf("cannot detect repository forge (auto detects github.com, *.ghe.com and gitlab.com); for a self-hosted server select its Git service or pass --clone-forge github or gitlab")
	}
	return nil
}

// GitHubEnterpriseHost is the GitHub Enterprise host in the recorded clone URL,
// lower-cased, or "" when the project is on github.com, on another service, or
// was never recorded. Landing treats it as the one enterprise host the
// workstation's gh may contact for this VM, because unlike a checkout's remote
// the guest cannot change it. A URL with a port is excluded: gh has no way to
// name one.
func (c CreateConfig) GitHubEnterpriseHost() string {
	forge, err := ResolveCloneForge(c.CloneURL, c.CloneForge)
	if err != nil || forge != "github" {
		return ""
	}
	u, err := url.Parse(c.CloneURL)
	if err != nil || u.Port() != "" || strings.EqualFold(u.Hostname(), "github.com") {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
