package landgh

import (
	"fmt"
	"regexp"
	"strings"
)

// GitHubHost is the public GitHub host.
const GitHubHost = "github.com"

// Repo is one repository together with the GitHub host it lives on.
//
// The host is always explicit, github.com included. An unqualified gh call goes
// to whatever host the user's GH_HOST or sole login names, so a workstation set
// up for an enterprise host would otherwise look a github.com checkout up there.
type Repo struct {
	Host    string
	OrgRepo string
}

// RepoFor decides whether the workstation's gh may act on a checkout, and on
// which host. remoteHost and orgRepo come from the checkout's remote, which the
// guest can rewrite at will; enterpriseHost is the host-side fact, the GitHub
// Enterprise host in the clone URL recorded when the VM was created
// (vm.CreateConfig.GitHubEnterpriseHost), or "".
//
// The remote may only SELECT between github.com and enterpriseHost. It can never
// introduce a host, because gh sends GH_ENTERPRISE_TOKEN to any host it does not
// know: a VM that could name one could collect the workstation's token.
func RepoFor(remoteHost, orgRepo, enterpriseHost string) (Repo, bool) {
	switch {
	case strings.EqualFold(remoteHost, GitHubHost):
		return Repo{Host: GitHubHost, OrgRepo: orgRepo}, true
	case enterpriseHost != "" && strings.EqualFold(remoteHost, enterpriseHost):
		return Repo{Host: enterpriseHost, OrgRepo: orgRepo}, true
	}
	return Repo{}, false
}

// hostPattern is a bare DNS name: no port, path, userinfo or leading hyphen.
var hostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

func validateHost(host string) error {
	if !hostPattern.MatchString(host) {
		return fmt.Errorf("landgh: invalid GitHub host %q", host)
	}
	return nil
}

// validate checks both halves. Every function that builds a gh call or a URL
// from a Repo calls it first; see validateOrgRepo for why that is a security
// control and not a formality.
func (r Repo) validate() error {
	if err := validateHost(r.Host); err != nil {
		return err
	}
	return validateOrgRepo(r.OrgRepo)
}
