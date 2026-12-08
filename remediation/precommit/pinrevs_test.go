package precommit

import (
	"encoding/json"
	"io/ioutil"
	"net/http"
	"path"
	"strings"
	"testing"

	"github.com/jarcoal/httpmock"
)

const (
	gitleaksCommitURL       = "https://api.github.com/repos/gitleaks/gitleaks/commits/v8.30.1"
	gitleaksCommitSHA       = "83d9cd684c87d95d656c1458ef04895a7f1cbd8e"
	precommitHooksCommitURL = "https://api.github.com/repos/pre-commit/pre-commit-hooks/commits/v6.0.0"
	precommitHooksCommitSHA = "3e8a8703264a2f4a69428a0aa4dcb512790b2c8c"
)

// hooksToAdd returns the hooks passed to UpdatePrecommitConfig in the tests.
// They are spelled out here, not read with GetHooks, so that bumping a rev in
// precommit-config.yml does not change the commits the tests have to mock.
func hooksToAdd() []Repo {
	return []Repo{
		{
			Repo:  "https://github.com/gitleaks/gitleaks",
			Rev:   "v8.30.1",
			Hooks: []Hook{{Id: "gitleaks"}},
		},
		{
			Repo:  "https://github.com/pre-commit/pre-commit-hooks",
			Rev:   "v6.0.0",
			Hooks: []Hook{{Id: "end-of-file-fixer"}, {Id: "trailing-whitespace"}},
		},
	}
}

func getPinRevsRequest(t *testing.T, content string, pinRevs bool) string {
	request, err := json.Marshal(UpdatePrecommitConfigRequest{Content: content, PinRevs: pinRevs})
	if err != nil {
		t.Fatalf("unable to marshal request: %v", err)
	}
	return string(request)
}

func TestUpdatePrecommitConfigPinRevs(t *testing.T) {
	const inputDirectory = "../../testfiles/precommit/input"
	const outputDirectory = "../../testfiles/precommit/output"

	tests := []struct {
		fileName string
		pinRevs  bool
		hooks    []Repo
		// number of times each commit is expected to be looked up
		gitleaksLookups       int
		precommitHooksLookups int
	}{
		{
			// every repo written into a new file is pinned
			fileName:              "pin-revs-new-file.yml",
			pinRevs:               true,
			hooks:                 hooksToAdd(),
			gitleaksLookups:       1,
			precommitHooksLookups: 1,
		},
		{
			// a repo that is already in the file gets the new hook but keeps
			// its rev; only the repo that is added is pinned, in the
			// indentation style of the file
			fileName: "pin-revs-existing-repo.yml",
			pinRevs:  true,
			hooks: []Repo{
				hooksToAdd()[0],
				{
					Repo:  "https://github.com/pre-commit/pre-commit-hooks",
					Rev:   "v6.0.0",
					Hooks: []Hook{{Id: "end-of-file-fixer"}},
				},
			},
			gitleaksLookups:       1,
			precommitHooksLookups: 0,
		},
		{
			// without PinRevs the recommended tags are written and no commit
			// is looked up
			fileName:              "pin-revs-disabled.yml",
			pinRevs:               false,
			hooks:                 hooksToAdd(),
			gitleaksLookups:       0,
			precommitHooksLookups: 0,
		},
	}

	for _, test := range tests {
		t.Run(test.fileName, func(t *testing.T) {
			httpmock.Activate()
			defer httpmock.DeactivateAndReset()

			httpmock.RegisterResponder("GET", gitleaksCommitURL,
				httpmock.NewStringResponder(200, gitleaksCommitSHA))
			httpmock.RegisterResponder("GET", precommitHooksCommitURL,
				httpmock.NewStringResponder(200, precommitHooksCommitSHA))

			input, err := ioutil.ReadFile(path.Join(inputDirectory, test.fileName))
			if err != nil {
				t.Fatalf("unable to read input: %v", err)
			}
			expectedOutput, err := ioutil.ReadFile(path.Join(outputDirectory, test.fileName))
			if err != nil {
				t.Fatalf("unable to read expected output: %v", err)
			}

			output, err := UpdatePrecommitConfig(getPinRevsRequest(t, string(input), test.pinRevs), test.hooks)
			if err != nil {
				t.Fatalf("Error not expected: %s", err)
			}

			if string(expectedOutput) != output.FinalOutput {
				t.Errorf("test failed %s did not match expected output\n%s", test.fileName, output.FinalOutput)
			}
			if !output.IsChanged {
				t.Errorf("test failed %s did not match IsChanged, Expected: true Got: false", test.fileName)
			}

			callCount := httpmock.GetCallCountInfo()
			if got := callCount["GET "+gitleaksCommitURL]; got != test.gitleaksLookups {
				t.Errorf("test failed %s looked up the gitleaks commit %d times, expected %d", test.fileName, got, test.gitleaksLookups)
			}
			if got := callCount["GET "+precommitHooksCommitURL]; got != test.precommitHooksLookups {
				t.Errorf("test failed %s looked up the pre-commit-hooks commit %d times, expected %d", test.fileName, got, test.precommitHooksLookups)
			}
			if got, expected := httpmock.GetTotalCallCount(), test.gitleaksLookups+test.precommitHooksLookups; got != expected {
				t.Errorf("test failed %s made %d requests, expected %d", test.fileName, got, expected)
			}
		})
	}
}

func TestUpdatePrecommitConfigPinRevsError(t *testing.T) {
	httpmock.Activate()
	defer httpmock.DeactivateAndReset()

	httpmock.RegisterResponder("GET", gitleaksCommitURL,
		httpmock.NewStringResponder(http.StatusNotFound, `{"message": "Not Found"}`))
	httpmock.RegisterResponder("GET", precommitHooksCommitURL,
		httpmock.NewStringResponder(200, precommitHooksCommitSHA))

	// a rev that cannot be resolved must fail the update: writing the tag
	// instead would silently drop the pinning that was asked for
	output, err := UpdatePrecommitConfig(getPinRevsRequest(t, "", true), hooksToAdd())
	if err == nil {
		t.Fatalf("Error expected, got output\n%s", output.FinalOutput)
	}
	if output != nil {
		t.Errorf("no output expected on error, got\n%s", output.FinalOutput)
	}
	for _, expected := range []string{"v8.30.1", "https://github.com/gitleaks/gitleaks"} {
		if !strings.Contains(err.Error(), expected) {
			t.Errorf("error %q does not mention %s", err, expected)
		}
	}
}

func TestGetPinnedRev(t *testing.T) {
	const pinnedGitleaksRev = gitleaksCommitSHA + "  # frozen: v8.30.1"

	tests := []struct {
		name          string
		repo          string
		rev           string
		commitSHA     string
		expectedRev   string
		expectedCalls int
		expectedError bool
	}{
		{
			name:          "tag is pinned to its commit",
			repo:          "https://github.com/gitleaks/gitleaks",
			rev:           "v8.30.1",
			commitSHA:     gitleaksCommitSHA,
			expectedRev:   pinnedGitleaksRev,
			expectedCalls: 1,
		},
		{
			name:          "repo url with .git suffix",
			repo:          "https://github.com/gitleaks/gitleaks.git",
			rev:           "v8.30.1",
			commitSHA:     gitleaksCommitSHA,
			expectedRev:   pinnedGitleaksRev,
			expectedCalls: 1,
		},
		{
			name:          "repo url with trailing slash",
			repo:          "https://github.com/gitleaks/gitleaks/",
			rev:           "v8.30.1",
			commitSHA:     gitleaksCommitSHA,
			expectedRev:   pinnedGitleaksRev,
			expectedCalls: 1,
		},
		{
			name:          "rev that already is a commit SHA is kept",
			repo:          "https://github.com/gitleaks/gitleaks",
			rev:           gitleaksCommitSHA,
			expectedRev:   gitleaksCommitSHA,
			expectedCalls: 0,
		},
		{
			name:          "repo that is not on github.com is kept",
			repo:          "https://gitlab.com/gitleaks/gitleaks",
			rev:           "v8.30.1",
			expectedRev:   "v8.30.1",
			expectedCalls: 0,
		},
		{
			name:          "url that is not a repo is kept",
			repo:          "https://github.com/gitleaks/gitleaks/tree/master",
			rev:           "v8.30.1",
			expectedRev:   "v8.30.1",
			expectedCalls: 0,
		},
		{
			name:          "response that is not a commit SHA is an error",
			repo:          "https://github.com/gitleaks/gitleaks",
			rev:           "v8.30.1",
			commitSHA:     "not-a-sha",
			expectedCalls: 1,
			expectedError: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			httpmock.Activate()
			defer httpmock.DeactivateAndReset()

			httpmock.RegisterResponder("GET", gitleaksCommitURL,
				httpmock.NewStringResponder(200, test.commitSHA))

			rev, err := getPinnedRev(test.repo, test.rev)
			if test.expectedError {
				if err == nil {
					t.Errorf("Error expected, got rev %q", rev)
				}
			} else if err != nil {
				t.Errorf("Error not expected: %s", err)
			}
			if rev != test.expectedRev {
				t.Errorf("expected rev %q, got %q", test.expectedRev, rev)
			}
			if got := httpmock.GetTotalCallCount(); got != test.expectedCalls {
				t.Errorf("expected %d requests, got %d", test.expectedCalls, got)
			}
		})
	}
}
