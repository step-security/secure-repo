package precommit

import (
	"context"
	"fmt"
	"os"
	"regexp"

	"github.com/google/go-github/v40/github"
	"github.com/step-security/secure-repo/remediation/workflow/pin"
	"golang.org/x/oauth2"
)

// githubRepoRegex matches the URL of a hook repo hosted on github.com and
// captures its owner and name.
var githubRepoRegex = regexp.MustCompile(`^https://github\.com/([^/]+)/([^/]+?)(?:\.git)?/?$`)

// getPinnedRev resolves the rev of a hook repo to the full-length commit SHA
// it points to and returns the value to write for the rev key, in the format
// of `pre-commit autoupdate --freeze`:
//
//	<commit SHA>  # frozen: <rev>
//
// The comment keeps the tag readable next to the SHA, and pre-commit keeps it
// in step whenever it updates the rev. A rev that already is a commit SHA is
// returned as it is, and so is the rev of a repo that is not hosted on
// github.com, since its commit cannot be looked up with the GitHub API.
func getPinnedRev(repoURL, rev string) (string, error) {
	if isCommitSHA(rev) {
		return rev, nil
	}

	match := githubRepoRegex.FindStringSubmatch(repoURL)
	if match == nil {
		return rev, nil
	}
	owner, repo := match[1], match[2]

	// use secure repo token, same as for pinning actions
	PAT := os.Getenv("SECURE_REPO_PAT")
	if PAT == "" {
		PAT = os.Getenv("PAT")
	}

	ctx := context.Background()
	ts := oauth2.StaticTokenSource(
		&oauth2.Token{AccessToken: PAT},
	)
	client := github.NewClient(oauth2.NewClient(ctx, ts))

	commitSHA, _, err := client.Repositories.GetCommitSHA1(ctx, owner, repo, rev, "")
	if err != nil {
		return "", fmt.Errorf("unable to pin rev %s of %s: %v", rev, repoURL, err)
	}
	if !isCommitSHA(commitSHA) {
		return "", fmt.Errorf("unable to pin rev %s of %s: unexpected commit SHA %q", rev, repoURL, commitSHA)
	}

	return fmt.Sprintf("%s  # frozen: %s", commitSHA, rev), nil
}

// isCommitSHA returns true if the given rev is a full-length commit SHA.
func isCommitSHA(rev string) bool {
	return len(rev) == 40 && pin.IsAllHex(rev)
}
