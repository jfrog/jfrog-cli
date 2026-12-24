package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	artUtils "github.com/jfrog/jfrog-cli-core/v2/artifactory/utils"
	coreBuild "github.com/jfrog/jfrog-cli-core/v2/common/build"
	coretests "github.com/jfrog/jfrog-cli-core/v2/utils/tests"
	rtutils "github.com/jfrog/jfrog-client-go/artifactory/services/utils"
	"github.com/jfrog/jfrog-client-go/http/httpclient"
	"github.com/jfrog/jfrog-client-go/utils/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jfrog/jfrog-cli/utils/tests"
)

// Agent Skills e2e suite: Skills remote (GitHub) and virtual repositories (RTECO-2796).
//
// Run:
//
//	go test -v github.com/jfrog/jfrog-cli --timeout 0 -test.agentSkills=true -test.run 'TestAgentSkillsGitHub'
//
// How the tests work:
//   - The Artifactory server downloads from GitHub, the CLI does not. The server therefore needs access
//     to github.com (the upstream URL can be changed with JFROG_TESTS_SKILLS_GITHUB_URL).
//   - Every test creates its own Skills remote and virtual repositories with unique names and deletes
//     them at the end. The suite's local repository is the first member of the virtual repositories.
//   - GitHub skills come from two public sample repositories, see the ghSource* constants.
//     Do not move the tag or force-push these repositories: several tests pin the tag and the commits.
//   - Discovery without --repo counts every skills repository of the server (local, remote and virtual).
//     The tests that depend on it run sequentially and only assert what is true on any server with
//     more than one skills repository.
//   - JFROG_CLI_TEST_SKILLS_THROTTLE_MS adds a pause before each CLI call, for servers behind a
//     rate limiting proxy.

const (
	ghSourceA = "udaykb2/sample-skills-a"
	ghSourceB = "udaykb2/sample-skills-b"

	ghSkillOnlyInA = "only-in-a"    // only in ghSourceA
	ghSkillShared  = "shared-skill" // in ghSourceA and in ghSourceB
	ghSkillTagged  = "tagged-skill" // only in ghSourceB, tag ghTag

	ghTag          = "v1.0.0"
	ghTaggedCommit = "4d81a806703b6fc32a8a4815da0d92f02638648c" // ghSkillTagged at ghTag
	ghOlderCommit  = "f230879b4cd53e6bc8287b3816711c2bed1f5819" // an older commit of ghSourceA that has ghSkillOnlyInA

	envSkillsAllowGitHub = "JFROG_SKILLS_ALLOW_GITHUB_INSTALL"
	envSkillsThrottleMs  = "JFROG_CLI_TEST_SKILLS_THROTTLE_MS"
	envSkillsGitHubURL   = "JFROG_TESTS_SKILLS_GITHUB_URL"
	envSkillsRepo        = "JFROG_SKILLS_REPO"
)

var fullCommitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// skillsGitHubRepos are the repositories one test creates.
type skillsGitHubRepos struct {
	local            string // the test's local repository, a member of the virtual repositories
	remote           string // Skills remote repository, upstream github.com
	virtual          string // members: local, remote; default deployment repository: local
	virtualLocalOnly string // members: local only (no GitHub remote)
	virtualNoDeploy  string // members: local only, no default deployment repository
}

// Repository kinds for setupGitHubTest.
const (
	kindVirtual         = "virtual"          // creates the remote repository and the virtual repository
	kindRemote          = "remote"           // creates the remote repository only
	kindVirtualLocal    = "virtual-local"    // a virtual repository with a local member only
	kindVirtualNoDeploy = "virtual-nodeploy" // a virtual repository without a default deployment repository
)

// setupGitHubTest prepares a test: the local repository of the test, no GitHub opt-in in the environment,
// and the repositories of the requested kinds. Everything is deleted when the test ends
// (virtual repositories first, then the remote repository, then the local repository).
func setupGitHubTest(t *testing.T, kinds ...string) skillsGitHubRepos {
	t.Helper()
	initAgentSkillsTest(t)
	t.Cleanup(cleanAgentSkillsTest)
	t.Setenv(envSkillsAllowGitHub, "")
	t.Setenv(envSkillsRepo, "")
	suffix := "-" + strconv.FormatInt(time.Now().UnixNano()/int64(time.Millisecond), 10)
	repos := skillsGitHubRepos{
		local:            tests.AgentSkillsLocalRepo,
		remote:           "cli-agent-skills-gh-remote" + suffix,
		virtual:          "cli-agent-skills-gh-virtual" + suffix,
		virtualLocalOnly: "cli-agent-skills-gh-vlocal" + suffix,
		virtualNoDeploy:  "cli-agent-skills-gh-vnodeploy" + suffix,
	}
	has := func(kind string) bool {
		for _, k := range kinds {
			if k == kind {
				return true
			}
		}
		return false
	}
	if has(kindVirtual) || has(kindRemote) {
		githubURL := os.Getenv(envSkillsGitHubURL)
		if githubURL == "" {
			githubURL = "https://github.com"
		}
		createSkillsRepo(t, fmt.Sprintf(`{"key":%q,"rclass":"remote","packageType":"skills","url":%q}`, repos.remote, githubURL), repos.remote)
		t.Cleanup(func() { deleteSkillsGitHubRepo(repos.remote) })
	}
	if has(kindVirtual) {
		createSkillsRepo(t, fmt.Sprintf(`{"key":%q,"rclass":"virtual","packageType":"skills","repositories":[%q,%q],"defaultDeploymentRepo":%q}`,
			repos.virtual, repos.local, repos.remote, repos.local), repos.virtual)
		t.Cleanup(func() { deleteSkillsGitHubRepo(repos.virtual) })
	}
	if has(kindVirtualLocal) {
		createSkillsRepo(t, fmt.Sprintf(`{"key":%q,"rclass":"virtual","packageType":"skills","repositories":[%q],"defaultDeploymentRepo":%q}`,
			repos.virtualLocalOnly, repos.local, repos.local), repos.virtualLocalOnly)
		t.Cleanup(func() { deleteSkillsGitHubRepo(repos.virtualLocalOnly) })
	}
	if has(kindVirtualNoDeploy) {
		createSkillsRepo(t, fmt.Sprintf(`{"key":%q,"rclass":"virtual","packageType":"skills","repositories":[%q]}`,
			repos.virtualNoDeploy, repos.local), repos.virtualNoDeploy)
		t.Cleanup(func() { deleteSkillsGitHubRepo(repos.virtualNoDeploy) })
	}
	return repos
}

// deleteSkillsGitHubRepo deletes a repository of createSkillsGitHubRepos. Cleanups run in reverse order,
// so the virtual repositories are deleted before the remote repository.
func deleteSkillsGitHubRepo(repo string) {
	skillsThrottle()
	if isRepoExist(repo) {
		execDeleteRepo(repo)
	}
}

func skillsThrottle() {
	if ms, err := strconv.Atoi(os.Getenv(envSkillsThrottleMs)); err == nil && ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
}

// isProxyRateLimit reports whether text is the nginx 403 page that a rate limiting proxy in front of the
// server returns. A real answer of the server never has this form.
func isProxyRateLimit(text string) bool {
	return strings.Contains(text, "403 Forbidden") && strings.Contains(text, "nginx")
}

const proxyRetries = 3

func ghRun(t *testing.T, args ...string) error {
	t.Helper()
	_, err := ghRunOut(t, args...)
	return err
}

func ghRunOut(t *testing.T, args ...string) (out string, err error) {
	t.Helper()
	for attempt := 0; attempt <= proxyRetries; attempt++ {
		skillsThrottle()
		out, err = runAgentSkillsCmdWithOutput(t, args...)
		if err == nil || !isProxyRateLimit(err.Error()+out) {
			return out, err
		}
		time.Sleep(20 * time.Second)
	}
	return out, err
}

// createSkillsRepo creates a repository from its JSON configuration, and retries when the proxy rate limits.
func createSkillsRepo(t *testing.T, config, name string) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt <= proxyRetries; attempt++ {
		skillsThrottle()
		resp, body, err := createSkillsRepoRequest(config, name)
		if err == nil && (resp == http.StatusOK || resp == http.StatusCreated) {
			return
		}
		lastErr = fmt.Errorf("create repository %s: status %d, error %v, body %s", name, resp, err, body)
		// Retry when the proxy rate limits or the network fails. Any other answer of the server is final.
		if err == nil && !isProxyRateLimit(string(body)) {
			break
		}
		time.Sleep(20 * time.Second)
	}
	require.NoError(t, lastErr)
}

func createSkillsRepoRequest(config, name string) (int, []byte, error) {
	rtutils.AddHeader("Content-Type", "application/json", &artHttpDetails.Headers)
	client, err := httpclient.ClientBuilder().Build()
	if err != nil {
		return 0, nil, err
	}
	resp, body, err := client.SendPut(serverDetails.ArtifactoryUrl+"api/repositories/"+name, []byte(config), artHttpDetails, "")
	if resp == nil {
		return 0, body, err
	}
	return resp.StatusCode, body, err
}

// ghInstallSummary mirrors the JSON summary of install and update (with the commit of GitHub skills).
type ghInstallSummary struct {
	Slug    string                     `json:"slug"`
	Version string                     `json:"version"`
	Commit  string                     `json:"commit"`
	Results []agentSkillsSummaryResult `json:"results"`
}

func parseGhInstallSummary(t *testing.T, out string) ghInstallSummary {
	t.Helper()
	var summary ghInstallSummary
	require.NoError(t, json.Unmarshal([]byte(extractJSONPayload(t, out)), &summary), "summary JSON, output: %s", out)
	return summary
}

// ghManifest is .jfrog/skill-info.json with the GitHub fields.
type ghManifest struct {
	SchemaVersion    int    `json:"schemaVersion"`
	Repo             string `json:"repo"`
	Slug             string `json:"slug"`
	InstalledVersion string `json:"installedVersion"`
	InstalledLabel   string `json:"installedLabel"`
	Scope            string `json:"scope"`
	Agent            string `json:"agent"`
	ProjectDir       string `json:"projectDir"`
	Source           string `json:"source"`
	RequestedRef     string `json:"requestedRef"`
}

func ghManifestPath(installDir string) string {
	return filepath.Join(installDir, ".jfrog", "skill-info.json")
}

func readGhManifest(t *testing.T, installDir string) ghManifest {
	t.Helper()
	data, err := os.ReadFile(ghManifestPath(installDir)) // #nosec G304 -- path under the test temp dir
	require.NoError(t, err, "manifest of %s", installDir)
	var manifest ghManifest
	require.NoError(t, json.Unmarshal(data, &manifest))
	return manifest
}

// ageGhManifest rewrites the installed version of an install to an older commit, to simulate an
// install that is older than the repository.
func ageGhManifest(t *testing.T, installDir string) {
	t.Helper()
	manifest := readGhManifest(t, installDir)
	manifest.InstalledVersion = ghOlderCommit
	manifest.InstalledLabel = "" // an aged install: list shows the commit when there is no label
	data, err := json.MarshalIndent(manifest, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ghManifestPath(installDir), data, 0600))
}

// assertGitHubInstall checks one install of a GitHub skill: the files, and every field of the manifest.
func assertGitHubInstall(t *testing.T, installDir, repo, slug, source, commit, requestedRef string) ghManifest {
	t.Helper()
	assert.FileExists(t, filepath.Join(installDir, "SKILL.md"), "SKILL.md of %s", slug)
	manifest := readGhManifest(t, installDir)
	assert.Equal(t, 1, manifest.SchemaVersion, "schemaVersion")
	assert.Equal(t, repo, manifest.Repo, "repo")
	assert.Equal(t, slug, manifest.Slug, "slug")
	assert.Equal(t, source, manifest.Source, "source")
	assert.NotEmpty(t, manifest.InstalledLabel, "installedLabel: the server sends the label of the commit")
	assert.Equal(t, requestedRef, manifest.RequestedRef, "requestedRef")
	if commit != "" {
		assert.Equal(t, commit, manifest.InstalledVersion, "installedVersion is the full commit")
	} else {
		assert.Regexp(t, fullCommitPattern, manifest.InstalledVersion, "installedVersion is a full 40-character commit")
	}
	return manifest
}

// assertNothingInstalled checks that a failed install left nothing in base.
func assertNothingInstalled(t *testing.T, base, slug string) {
	t.Helper()
	assert.NoDirExists(t, filepath.Join(base, slug), "a failed command must not install %s", slug)
}

// ghInstallPath installs slug into a new temp dir with --path and --format=json, and returns the dir and the summary.
func ghInstallPath(t *testing.T, repo, slug string, extraArgs ...string) (base string, summary ghInstallSummary) {
	t.Helper()
	base = t.TempDir()
	args := append([]string{"install", slug, "--repo=" + repo, "--path=" + base, "--quiet", "--format=json"}, extraArgs...)
	out, err := ghRunOut(t, args...)
	require.NoError(t, err, "install %v", args)
	return base, parseGhInstallSummary(t, out)
}

// cacheGitHubSkill downloads a GitHub skill through repo, so that the remote repository caches it.
// Later commands without --source find the skill through search.
func cacheGitHubSkill(t *testing.T, repo, slug, source string, extraArgs ...string) {
	t.Helper()
	args := append([]string{"--source=" + source}, extraArgs...)
	ghInstallPath(t, repo, slug, args...)
}

// publishLocalSkillVia publishes a fixture skill through repo (a virtual repository stores it in its default
// deployment repository), with optional extra files, and waits until the versions API of repo lists it.
func publishLocalSkillVia(t *testing.T, repo, slug, version string, extraFiles map[string]string) {
	t.Helper()
	skillPath := createTestSkill(t, slug, version)
	for name, content := range extraFiles {
		require.NoError(t, os.WriteFile(filepath.Join(skillPath, name), []byte(content), 0600))
	}
	require.NoError(t, ghRun(t, "publish", skillPath, "--repo="+repo, "--skip-scan"))
	// The local repository of the run is shared by the tests, so a published skill must not stay.
	t.Cleanup(func() { _ = ghRun(t, "delete", slug, "--repo="+tests.AgentSkillsLocalRepo, "--version="+version) })
	ghAssertSkillExists(t, slug, version)
	waitForSkillIndexedInRepo(t, repo, slug, version)
}

// ghArtifactExists checks an artifact path in storage and retries when the rate limiting proxy answers 403.
func ghArtifactExists(t *testing.T, artifactPath string) bool {
	t.Helper()
	var err error
	for attempt := 0; attempt <= proxyRetries; attempt++ {
		skillsThrottle()
		var exists bool
		exists, err = skillArtifactExists(artifactPath)
		if err == nil {
			return exists
		}
		if !isProxyRateLimit(err.Error()) {
			break
		}
		time.Sleep(20 * time.Second)
	}
	require.NoError(t, err, "check artifact %s", artifactPath)
	return false
}

func ghAssertArtifactExists(t *testing.T, artifactPath string) {
	t.Helper()
	require.True(t, ghArtifactExists(t, artifactPath), "artifact should exist at %s", artifactPath)
}

func ghAssertArtifactMissing(t *testing.T, artifactPath string) {
	t.Helper()
	require.False(t, ghArtifactExists(t, artifactPath), "artifact should not exist at %s", artifactPath)
}

func ghAssertSkillExists(t *testing.T, slug, version string) {
	t.Helper()
	ghAssertArtifactExists(t, skillArtifactPath(tests.AgentSkillsLocalRepo, slug, version))
}

// ghAssertSkillAbsent waits until the skill version is gone from the local repository.
func ghAssertSkillAbsent(t *testing.T, slug, version string) {
	t.Helper()
	path := skillArtifactPath(tests.AgentSkillsLocalRepo, slug, version)
	require.NoError(t, retryWithBackoffSkills(t, "wait for "+path+" to be gone", func() error {
		if ghArtifactExists(t, path) {
			return fmt.Errorf("artifact %s still exists", path)
		}
		return nil
	}))
}

// ghRepoListRow is one row of list --repo --format=json (with the GitHub fields).
type ghRepoListRow struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Commit      string `json:"commit"`
}

// ghSearchRow is one row of search --format=json (with the GitHub fields).
type ghSearchRow struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	Repository string `json:"repository"`
	Source     string `json:"source"`
	Commit     string `json:"commit"`
}

// ghLocalListRow is one row of list --harness --format=json (with the GitHub fields).
type ghLocalListRow struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	Repo           string `json:"repo"`
	Path           string `json:"path"`
	Source         string `json:"source"`
	Commit         string `json:"commit"`
	RegistryLatest string `json:"registryLatest"`
	Status         string `json:"status"`
}

// ghListRepoRows runs list --repo=repo and waits until predicate accepts the rows. The Skills index can lag.
func ghListRepoRows(t *testing.T, repo string, extraArgs []string, description string, predicate func([]ghRepoListRow) error) []ghRepoListRow {
	t.Helper()
	var rows []ghRepoListRow
	require.NoError(t, retryWithBackoffSkills(t, description, func() error {
		out, err := ghRunOut(t, append([]string{"list", "--repo=" + repo, "--format=json"}, extraArgs...)...)
		if err != nil {
			return err
		}
		payload, err := findJSONPayload(out)
		if err != nil {
			return err
		}
		rows = nil
		if err := json.Unmarshal([]byte(payload), &rows); err != nil {
			return fmt.Errorf("parse list JSON: %w", err)
		}
		return predicate(rows)
	}))
	return rows
}

// ghSearchRows runs search and waits until predicate accepts the rows.
func ghSearchRows(t *testing.T, args []string, description string, predicate func([]ghSearchRow) error) []ghSearchRow {
	t.Helper()
	var rows []ghSearchRow
	require.NoError(t, retryWithBackoffSkills(t, description, func() error {
		out, err := ghRunOut(t, append([]string{"search"}, append(args, "--format=json")...)...)
		if err != nil {
			return err
		}
		payload, err := findJSONPayload(out)
		if err != nil {
			return err
		}
		rows = nil
		if err := json.Unmarshal([]byte(payload), &rows); err != nil {
			return fmt.Errorf("parse search JSON: %w", err)
		}
		return predicate(rows)
	}))
	return rows
}

func countRows[T any](rows []T, match func(T) bool) int {
	count := 0
	for _, row := range rows {
		if match(row) {
			count++
		}
	}
	return count
}

// ghGetCommitFromList reads the commit that list --repo shows for slug and source.
func ghGetCommitFromList(t *testing.T, repo, slug, source string) string {
	t.Helper()
	rows := ghListRepoRows(t, repo, nil, "wait for list --repo to show "+slug+" from "+source, func(rows []ghRepoListRow) error {
		if countRows(rows, func(r ghRepoListRow) bool { return r.Name == slug && strings.HasSuffix(r.Source, source) }) == 0 {
			return fmt.Errorf("list does not show %s from %s yet", slug, source)
		}
		return nil
	})
	for _, row := range rows {
		if row.Name == slug && strings.HasSuffix(row.Source, source) {
			return row.Commit
		}
	}
	return ""
}

func indexOfRow(rows []ghRepoListRow, name string) int {
	for i, row := range rows {
		if row.Name == name {
			return i
		}
	}
	return 0
}

// waitForSkillDeindexedInRepo polls the versions API of repo until slug@version is no longer listed.
func waitForSkillDeindexedInRepo(t *testing.T, repo, slug, version string) {
	t.Helper()
	description := fmt.Sprintf("wait for the Skills API to drop %s@%s in %s", slug, version, repo)
	require.NoError(t, retryWithBackoffSkills(t, description, func() error {
		sm, err := artUtils.CreateServiceManager(serverDetails, 0, 0, false)
		if err != nil {
			return err
		}
		exists, err := sm.SkillVersionExists(repo, slug, version)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("the Skills API still lists %s@%s in %s", slug, version, repo)
		}
		return nil
	}))
}

// ---------------------------------------------------------------------------
// Shared steps of the tests
// ---------------------------------------------------------------------------

// ghCached is a GitHub skill that a test downloads once, so that the remote repository caches it.
type ghCached struct{ slug, source, version string }

// cacheAndWaitForSearch caches the skills (an explicit --source install) and waits until the search index
// lists each of them with its source. Install without --source finds skills through this index.
func cacheAndWaitForSearch(t *testing.T, repo string, items ...ghCached) {
	t.Helper()
	for _, item := range items {
		if item.version != "" {
			cacheGitHubSkill(t, repo, item.slug, item.source, "--version="+item.version)
		} else {
			cacheGitHubSkill(t, repo, item.slug, item.source)
		}
	}
	for _, item := range items {
		ghSearchRows(t, []string{item.slug, "--repo=" + repo}, "wait for search to list "+item.slug+" from "+item.source, func(rows []ghSearchRow) error {
			if countRows(rows, func(r ghSearchRow) bool { return r.Name == item.slug && r.Source == item.source }) == 0 {
				return fmt.Errorf("search does not list %s from %s yet", item.slug, item.source)
			}
			return nil
		})
	}
}

// ghUpdate runs update --format=json through repo and returns the parsed summary with the command error.
func ghUpdate(t *testing.T, repo, slug string, args ...string) (ghInstallSummary, error) {
	t.Helper()
	out, err := ghRunOut(t, append([]string{"update", slug, "--repo=" + repo, "--quiet", "--format=json"}, args...)...)
	var summary ghInstallSummary
	if payload, payloadErr := findJSONPayload(out); payloadErr == nil {
		_ = json.Unmarshal([]byte(payload), &summary)
	}
	return summary, err
}

// ghInstallAndAge installs the default branch of a skill and rewrites the installed commit, as if the branch had
// moved since the install. It returns the base dir, the install dir and the current commit of the branch.
func ghInstallAndAge(t *testing.T, repo, slug, source string) (base, installDir, currentCommit string) {
	t.Helper()
	base, _ = ghInstallPath(t, repo, slug, "--source="+source)
	installDir = filepath.Join(base, slug)
	currentCommit = readGhManifest(t, installDir).InstalledVersion
	require.NotEqual(t, ghOlderCommit, currentCommit, "the sample repository must have a newer commit than %s", ghOlderCommit)
	ageGhManifest(t, installDir)
	return base, installDir, currentCommit
}

const ghNotFound = "was not found at the requested source, tag or commit"

// ghOptInHint are the texts that tell the user how to allow a GitHub install without --source.
var ghOptInHint = []string{"--allow-github-install", envSkillsAllowGitHub}

// ---------------------------------------------------------------------------
// Install from GitHub with --source
// ---------------------------------------------------------------------------

// An explicit --source is the user's choice, so no opt-in is needed, also in quiet mode.
// Covers the virtual and the remote repository, the add alias, the table output and --path.
func TestAgentSkillsGitHubInstallDefaultBranch(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)

	base, summary := ghInstallPath(t, repos.virtual, ghSkillOnlyInA, "--source="+ghSourceA)
	manifest := assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, "", "")
	assert.Equal(t, ghSkillOnlyInA, summary.Slug)
	assert.Equal(t, manifest.InstalledVersion, summary.Commit, "the JSON summary shows the full commit")
	// The label is the tag of the commit, or 0.0.0-<time>-<sha12> when the commit has no tag.
	assert.NotEmpty(t, summary.Version)
	require.Len(t, summary.Results, 1)
	assert.Equal(t, "ok", summary.Results[0].Status)
	assert.Equal(t, "(path)", manifest.Agent)

	// The same skill through the remote repository.
	base, _ = ghInstallPath(t, repos.remote, ghSkillOnlyInA, "--source="+ghSourceA)
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.remote, ghSkillOnlyInA, ghSourceA, manifest.InstalledVersion, "")

	// The add alias prints the install table and creates the missing directories of --path.
	base = filepath.Join(t.TempDir(), "missing", "nested")
	out, err := ghRunOut(t, "add", ghSkillOnlyInA, "--repo="+repos.virtual, "--source="+ghSourceA, "--path="+base, "--quiet")
	require.NoError(t, err)
	assert.Contains(t, out, "Installed")
	assert.Contains(t, out, "ok")
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, manifest.InstalledVersion, "")
}

func TestAgentSkillsGitHubInstallTag(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	base, summary := ghInstallPath(t, repos.virtual, ghSkillTagged, "--source="+ghSourceB, "--version="+ghTag)
	assertGitHubInstall(t, filepath.Join(base, ghSkillTagged), repos.virtual, ghSkillTagged, ghSourceB, ghTaggedCommit, ghTag)
	assert.Equal(t, ghTag, summary.Version, "the label of a tagged commit is the tag")
	assert.Equal(t, ghTaggedCommit, summary.Commit)
	require.Len(t, summary.Results, 1)
	assert.Equal(t, "ok", summary.Results[0].Status)
}

// A full commit installs that commit. The installed version is lower case, the requested ref keeps what the user typed.
func TestAgentSkillsGitHubInstallCommit(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)

	base, summary := ghInstallPath(t, repos.virtual, ghSkillOnlyInA, "--source="+ghSourceA, "--version="+ghOlderCommit)
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, ghOlderCommit, ghOlderCommit)
	assert.Equal(t, ghOlderCommit, summary.Commit)

	upper := strings.ToUpper(ghOlderCommit)
	base, summary = ghInstallPath(t, repos.virtual, ghSkillOnlyInA, "--source="+ghSourceA, "--version="+upper)
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, ghOlderCommit, upper)
	assert.Equal(t, ghOlderCommit, summary.Commit)
}

func TestAgentSkillsGitHubInstallHarnessProject(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	projectDir := t.TempDir()
	out, err := ghRunOut(t, "install", ghSkillTagged, "--repo="+repos.virtual, "--source="+ghSourceB, "--version="+ghTag,
		"--harness=cursor,claude-code", "--project-dir="+projectDir, "--quiet", "--format=json")
	require.NoError(t, err)
	summary := parseGhInstallSummary(t, out)
	statuses := map[string]string{}
	for _, result := range summary.Results {
		statuses[result.Agent] = result.Status
	}
	assert.Equal(t, map[string]string{"cursor": "ok", "claude-code": "ok"}, statuses)
	for _, harness := range []string{"cursor", "claude-code"} {
		manifest := assertGitHubInstall(t, filepath.Join(projectDir, skillProjectRelDir(harness), ghSkillTagged), repos.virtual, ghSkillTagged, ghSourceB, ghTaggedCommit, ghTag)
		assert.Equal(t, harness, manifest.Agent)
		assert.Equal(t, "project", manifest.Scope)
		assert.NotEmpty(t, manifest.ProjectDir)
	}
}

func TestAgentSkillsGitHubInstallHarnessGlobal(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	require.NoError(t, ghRun(t, "install", ghSkillTagged, "--repo="+repos.virtual, "--source="+ghSourceB, "--version="+ghTag,
		"--harness=cursor", "--global", "--quiet"))
	manifest := assertGitHubInstall(t, skillGlobalInstallDir(homeDir, "cursor", ghSkillTagged), repos.virtual, ghSkillTagged, ghSourceB, ghTaggedCommit, ghTag)
	assert.Equal(t, "global", manifest.Scope)
	assert.Empty(t, manifest.ProjectDir)
}

// One harness directory cannot be written (a file blocks it): the other harness is installed,
// the summary reports both, and the command fails.
func TestAgentSkillsGitHubInstallOneHarnessFails(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	projectDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, ".claude"), []byte("not a directory"), 0600))
	out, err := ghRunOut(t, "install", ghSkillTagged, "--repo="+repos.virtual, "--source="+ghSourceB, "--version="+ghTag,
		"--harness=cursor,claude-code", "--project-dir="+projectDir, "--quiet", "--format=json")
	assertErrorContainsAll(t, err, "installation failed")
	summary := parseGhInstallSummary(t, out)
	statuses := map[string]string{}
	for _, result := range summary.Results {
		statuses[result.Agent] = result.Status
	}
	assert.Equal(t, map[string]string{"cursor": "ok", "claude-code": "failed"}, statuses)
	assertGitHubInstall(t, filepath.Join(projectDir, skillProjectRelDir("cursor"), ghSkillTagged), repos.virtual, ghSkillTagged, ghSourceB, ghTaggedCommit, ghTag)
}

// Every wrong --version fails with a clear message, exits non-zero, installs nothing, and leaves an existing install as it was.
func TestAgentSkillsGitHubInstallWrongVersion(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	cases := []struct {
		name, version string
		want          []string
	}{
		{"unknown-tag", "v9.9.9", []string{ghNotFound}},
		{"short-commit", ghOlderCommit[:12], []string{ghNotFound, "full 40-character commit"}},
		{"nonexistent-full-commit", strings.Repeat("0", 40), []string{ghNotFound}},
		{"not-hex-40-characters", strings.Repeat("z", 40), []string{ghNotFound}},
		{"latest", "latest", []string{ghNotFound}},
		{"local-semver", "1.2.0", []string{ghNotFound}},
		{"text-with-special-characters", "v1 x&y", []string{ghNotFound}},
		// A label goes to the server in the tag parameter. An unknown label is not found.
		{"unknown-label", "0.0.0-20200101000000-000000000000", []string{ghNotFound}},
	}
	for _, tc := range cases {
		base := t.TempDir()
		err := ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--source="+ghSourceA, "--version="+tc.version, "--path="+base, "--quiet")
		assertErrorContainsAll(t, err, tc.want...)
		assertNothingInstalled(t, base, ghSkillOnlyInA)
	}

	// An existing install is not touched by a failed install.
	base, _ := ghInstallPath(t, repos.virtual, ghSkillTagged, "--source="+ghSourceB, "--version="+ghTag)
	before := readGhManifest(t, filepath.Join(base, ghSkillTagged))
	err := ghRun(t, "install", ghSkillTagged, "--repo="+repos.virtual, "--source="+ghSourceB, "--version=v9.9.9", "--path="+base, "--quiet")
	assertErrorContainsAll(t, err, ghNotFound)
	assert.Equal(t, before, readGhManifest(t, filepath.Join(base, ghSkillTagged)))
	assert.FileExists(t, filepath.Join(base, ghSkillTagged, "SKILL.md"))
}

// Every wrong --source or skill name fails with a clear message and installs nothing.
func TestAgentSkillsGitHubInstallWrongSource(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	cases := []struct {
		name, source, slug string
		want               []string
	}{
		{"unknown-source-repo", "udaykb2/no-such-repo-xyz", "", []string{ghNotFound}},
		{"source-dot-dot", "../..", "", []string{ghNotFound}},
		{"source-dot-git", "a/.git", "", []string{"invalid --source"}},
		{"source-without-slash", "foo", "", []string{"invalid --source", "owner/repo"}},
		{"source-with-three-parts", "a/b/c", "", []string{"invalid --source"}},
		{"source-url", "https://github.com/" + ghSourceA, "", []string{"invalid --source"}},
		{"source-host-path", "github.com/" + ghSourceA, "", []string{"invalid --source"}},
		{"invalid-skill-name", ghSourceA, "Bad_Skill.Name", []string{"Bad_Skill.Name"}},
	}
	for _, tc := range cases {
		slug := tc.slug
		if slug == "" {
			slug = ghSkillOnlyInA
		}
		base := t.TempDir()
		err := ghRun(t, "install", slug, "--repo="+repos.virtual, "--source="+tc.source, "--path="+base, "--quiet")
		assertErrorContainsAll(t, err, tc.want...)
		assertNothingInstalled(t, base, slug)
	}
}

// --source accepts the clone form of the repository: a .git suffix is removed, and the manifest holds owner/repo.
func TestAgentSkillsGitHubInstallSourceDotGit(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	base, _ := ghInstallPath(t, repos.virtual, ghSkillOnlyInA, "--source="+ghSourceA+".git")
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, "", "")
}

// A failed install does not leave the folder of --path behind: it is created only when the skill is installed.
func TestAgentSkillsGitHubInstallFailureLeavesNoFolder(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	root := t.TempDir()
	base := filepath.Join(root, "new", "nested")
	err := ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--source="+ghSourceA, "--version=v9.9.9", "--path="+base, "--quiet")
	assertErrorContainsAll(t, err, ghNotFound)
	assert.NoDirExists(t, filepath.Join(root, "new"), "the folders of --path stay absent after a failed install")
}

// --source needs a repository with a GitHub remote: a local repository says so, a virtual repository with
// local members only has nothing to download from.
func TestAgentSkillsGitHubInstallSourceWithoutGitHubRemote(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtualLocal)
	base := t.TempDir()
	err := ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.local, "--source="+ghSourceA, "--path="+base, "--quiet")
	assertErrorContainsAll(t, err, "has no GitHub remote", repos.local)
	assertNothingInstalled(t, base, ghSkillOnlyInA)

	err = ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtualLocalOnly, "--source="+ghSourceA, "--path="+base, "--quiet")
	assertErrorContainsAll(t, err, ghNotFound)
	assertNothingInstalled(t, base, ghSkillOnlyInA)
}

// ---------------------------------------------------------------------------
// Install without --source: the opt-in gate and source discovery
// ---------------------------------------------------------------------------

// The CLI picks a cached GitHub skill on its own only with --allow-github-install or
// JFROG_SKILLS_ALLOW_GITHUB_INSTALL=true. Without it, quiet mode fails with a hint.
func TestAgentSkillsGitHubOptInGate(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	cacheAndWaitForSearch(t, repos.virtual, ghCached{ghSkillOnlyInA, ghSourceA, ""})

	base := t.TempDir()
	err := ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--path="+base, "--quiet")
	assertErrorContainsAll(t, err, append([]string{"known from GitHub source(s) " + ghSourceA, "--source owner/repo"}, ghOptInHint...)...)
	assertNothingInstalled(t, base, ghSkillOnlyInA)

	// Another value of the env var is not an opt-in.
	t.Setenv(envSkillsAllowGitHub, "false")
	err = ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--path="+base, "--quiet")
	assertErrorContainsAll(t, err, ghOptInHint...)
	assertNothingInstalled(t, base, ghSkillOnlyInA)
	t.Setenv(envSkillsAllowGitHub, "")

	// The flag installs without asking.
	flagBase := t.TempDir()
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--path="+flagBase, "--quiet", "--allow-github-install"))
	assertGitHubInstall(t, filepath.Join(flagBase, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, "", "")

	// The env var installs without asking.
	t.Setenv(envSkillsAllowGitHub, "true")
	envBase := t.TempDir()
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--path="+envBase, "--quiet"))
	assertGitHubInstall(t, filepath.Join(envBase, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, "", "")
}

// The same gate through a remote repository.
func TestAgentSkillsGitHubOptInRemoteRepo(t *testing.T) {
	repos := setupGitHubTest(t, kindRemote)
	cacheAndWaitForSearch(t, repos.remote, ghCached{ghSkillOnlyInA, ghSourceA, ""})
	base := t.TempDir()
	assertErrorContainsAll(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.remote, "--path="+base, "--quiet"), ghOptInHint...)
	assertNothingInstalled(t, base, ghSkillOnlyInA)
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.remote, "--path="+base, "--quiet", "--allow-github-install"))
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.remote, ghSkillOnlyInA, ghSourceA, "", "")
}

// A skill with several sources is never picked by the CLI, with or without the opt-in. --source chooses.
func TestAgentSkillsGitHubOptInTwoSources(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	cacheAndWaitForSearch(t, repos.virtual, ghCached{ghSkillShared, ghSourceA, ""}, ghCached{ghSkillShared, ghSourceB, ""})

	base := t.TempDir()
	err := ghRun(t, "install", ghSkillShared, "--repo="+repos.virtual, "--path="+base, "--quiet")
	assertErrorContainsAll(t, err, ghSourceA, ghSourceB, "--source owner/repo")
	assertNothingInstalled(t, base, ghSkillShared)

	err = ghRun(t, "install", ghSkillShared, "--repo="+repos.virtual, "--path="+base, "--quiet", "--allow-github-install")
	assertErrorContainsAll(t, err, "exists in several GitHub sources", ghSourceA, ghSourceB, "--source owner/repo")
	assertNothingInstalled(t, base, ghSkillShared)

	require.NoError(t, ghRun(t, "install", ghSkillShared, "--repo="+repos.virtual, "--source="+ghSourceB, "--path="+base, "--quiet"))
	assertGitHubInstall(t, filepath.Join(base, ghSkillShared), repos.virtual, ghSkillShared, ghSourceB, "", "")
}

func TestAgentSkillsGitHubOptInSkillNotFound(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	base := t.TempDir()
	for _, extra := range [][]string{nil, {"--allow-github-install"}} {
		err := ghRun(t, append([]string{"install", "no-such-skill-xyz", "--repo=" + repos.virtual, "--path=" + base, "--quiet"}, extra...)...)
		assertErrorContainsAll(t, err, "skill 'no-such-skill-xyz' was not found in JFrog repository", "--source owner/repo")
		assertNothingInstalled(t, base, "no-such-skill-xyz")
	}
}

// --version of a skill without a local version is a tag or a commit of a cached GitHub skill.
// The CLI uses it that way only with the opt-in (a terminal asks).
func TestAgentSkillsGitHubOptInVersionWithoutSource(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	cacheAndWaitForSearch(t, repos.virtual, ghCached{ghSkillTagged, ghSourceB, ghTag})

	base := t.TempDir()
	err := ghRun(t, "install", ghSkillTagged, "--repo="+repos.virtual, "--version="+ghTag, "--path="+base, "--quiet")
	assertErrorContainsAll(t, err, "has no local versions", "tag or commit", "--source owner/repo", "--allow-github-install")
	assertNothingInstalled(t, base, ghSkillTagged)

	require.NoError(t, ghRun(t, "install", ghSkillTagged, "--repo="+repos.virtual, "--version="+ghTag, "--path="+base, "--quiet", "--allow-github-install"))
	assertGitHubInstall(t, filepath.Join(base, ghSkillTagged), repos.virtual, ghSkillTagged, ghSourceB, ghTaggedCommit, ghTag)
}

// A skill with a local version is a local skill: the GitHub skill with the same name is not used and no opt-in is needed.
func TestAgentSkillsGitHubOptInLocalSkillWins(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	cacheAndWaitForSearch(t, repos.virtual, ghCached{ghSkillOnlyInA, ghSourceA, ""})
	publishLocalSkillVia(t, repos.virtual, ghSkillOnlyInA, "1.0.0", nil)

	base := t.TempDir()
	out, err := ghRunOut(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--path="+base, "--quiet", "--format=json")
	require.NoError(t, err)
	summary := parseGhInstallSummary(t, out)
	assert.Equal(t, "1.0.0", summary.Version)
	assert.Empty(t, summary.Commit, "a local skill has no commit")
	manifest := readGhManifest(t, filepath.Join(base, ghSkillOnlyInA))
	assert.Equal(t, "1.0.0", manifest.InstalledVersion)
	assert.Empty(t, manifest.Source, "a local skill has no source")
	assert.Empty(t, manifest.RequestedRef)
	assert.Equal(t, repos.virtual, manifest.Repo)
}

// ---------------------------------------------------------------------------
// What an install leaves on disk
// ---------------------------------------------------------------------------

// The same source merges into an existing folder. Another source replaces the whole folder.
func TestAgentSkillsGitHubInstallMergeAndReplace(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)

	base, _ := ghInstallPath(t, repos.virtual, ghSkillOnlyInA, "--source="+ghSourceA)
	installDir := filepath.Join(base, ghSkillOnlyInA)
	stale := filepath.Join(installDir, "stale.txt")
	require.NoError(t, os.WriteFile(stale, []byte("stale"), 0600))
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--source="+ghSourceA, "--path="+base, "--quiet"))
	assert.FileExists(t, stale, "install over an install of the same source merges the files")
	assertGitHubInstall(t, installDir, repos.virtual, ghSkillOnlyInA, ghSourceA, "", "")

	base, _ = ghInstallPath(t, repos.virtual, ghSkillShared, "--source="+ghSourceA)
	installDir = filepath.Join(base, ghSkillShared)
	fromA := filepath.Join(installDir, "from-source-a.txt")
	require.NoError(t, os.WriteFile(fromA, []byte("a"), 0600))
	require.NoError(t, ghRun(t, "install", ghSkillShared, "--repo="+repos.virtual, "--source="+ghSourceB, "--path="+base, "--quiet"))
	assert.NoFileExists(t, fromA, "a skill of another source replaces the whole folder")
	assertGitHubInstall(t, installDir, repos.virtual, ghSkillShared, ghSourceB, "", "")
}

// A GitHub skill replaces a local skill in the folder, and a local skill replaces a GitHub skill. No file stays.
func TestAgentSkillsGitHubInstallOverLocalReplaces(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	publishLocalSkillVia(t, repos.virtual, ghSkillOnlyInA, "1.0.0", map[string]string{"local-only.txt": "local"})

	base := t.TempDir()
	installDir := filepath.Join(base, ghSkillOnlyInA)
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--version=1.0.0", "--path="+base, "--quiet"))
	require.FileExists(t, filepath.Join(installDir, "local-only.txt"))
	assert.Empty(t, readGhManifest(t, installDir).Source)

	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--source="+ghSourceA, "--path="+base, "--quiet"))
	assert.NoFileExists(t, filepath.Join(installDir, "local-only.txt"), "no file of the local skill stays")
	assertGitHubInstall(t, installDir, repos.virtual, ghSkillOnlyInA, ghSourceA, "", "")

	githubOnly := filepath.Join(installDir, "github-only.txt")
	require.NoError(t, os.WriteFile(githubOnly, []byte("github"), 0600))
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--version=1.0.0", "--path="+base, "--quiet"))
	manifest := readGhManifest(t, installDir)
	assert.Equal(t, "1.0.0", manifest.InstalledVersion)
	assert.Empty(t, manifest.Source)
	assert.Empty(t, manifest.RequestedRef)
	assert.FileExists(t, filepath.Join(installDir, "local-only.txt"))
	assert.NoFileExists(t, githubOnly, "no file of the GitHub skill stays")
}

// ---------------------------------------------------------------------------
// Update
// ---------------------------------------------------------------------------

// A moved default branch installs the new commit and replaces the folder. The same commit is skipped,
// --force installs it again, and --dry-run changes nothing.
func TestAgentSkillsGitHubUpdateMovedBranch(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)

	base, installDir, current := ghInstallAndAge(t, repos.virtual, ghSkillOnlyInA, ghSourceA)
	stale := filepath.Join(installDir, "stale.txt")
	require.NoError(t, os.WriteFile(stale, []byte("stale"), 0600))

	// --dry-run first: nothing changes.
	aged := readGhManifest(t, installDir)
	_, err := ghUpdate(t, repos.virtual, ghSkillOnlyInA, "--path="+base, "--dry-run")
	require.NoError(t, err)
	assert.Equal(t, aged, readGhManifest(t, installDir))
	assert.FileExists(t, stale)

	summary, err := ghUpdate(t, repos.virtual, ghSkillOnlyInA, "--path="+base)
	require.NoError(t, err)
	assert.Equal(t, current, summary.Commit)
	require.Len(t, summary.Results, 1)
	assert.Equal(t, "ok", summary.Results[0].Status)
	assertGitHubInstall(t, installDir, repos.virtual, ghSkillOnlyInA, ghSourceA, current, "")
	assert.NoFileExists(t, stale, "update replaces the folder, no stale file stays")

	// The same commit is skipped.
	before := readGhManifest(t, installDir)
	summary, err = ghUpdate(t, repos.virtual, ghSkillOnlyInA, "--path="+base)
	require.NoError(t, err)
	require.Len(t, summary.Results, 1)
	assert.Equal(t, "skipped", summary.Results[0].Status)
	assert.Equal(t, before, readGhManifest(t, installDir))

	// --force installs the same commit again and removes stale files.
	require.NoError(t, os.WriteFile(stale, []byte("stale"), 0600))
	summary, err = ghUpdate(t, repos.virtual, ghSkillOnlyInA, "--path="+base, "--force")
	require.NoError(t, err)
	require.Len(t, summary.Results, 1)
	assert.Equal(t, "ok", summary.Results[0].Status)
	assert.Equal(t, before, readGhManifest(t, installDir))
	assert.NoFileExists(t, stale)
}

// A tag pin stays a tag. A commit pin stays a commit.
func TestAgentSkillsGitHubUpdatePins(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)

	base, _ := ghInstallPath(t, repos.virtual, ghSkillTagged, "--source="+ghSourceB, "--version="+ghTag)
	installDir := filepath.Join(base, ghSkillTagged)
	ageGhManifest(t, installDir)
	summary, err := ghUpdate(t, repos.virtual, ghSkillTagged, "--path="+base)
	require.NoError(t, err)
	assert.Equal(t, ghTaggedCommit, summary.Commit)
	assertGitHubInstall(t, installDir, repos.virtual, ghSkillTagged, ghSourceB, ghTaggedCommit, ghTag)

	base, _ = ghInstallPath(t, repos.virtual, ghSkillOnlyInA, "--source="+ghSourceA, "--version="+ghOlderCommit)
	installDir = filepath.Join(base, ghSkillOnlyInA)
	summary, err = ghUpdate(t, repos.virtual, ghSkillOnlyInA, "--path="+base)
	require.NoError(t, err)
	require.Len(t, summary.Results, 1)
	assert.Equal(t, "skipped", summary.Results[0].Status, "the commit did not change")
	assertGitHubInstall(t, installDir, repos.virtual, ghSkillOnlyInA, ghSourceA, ghOlderCommit, ghOlderCommit)
}

// --version changes the pin. A wrong value fails and leaves the install as it was.
func TestAgentSkillsGitHubUpdateVersion(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)

	base, installDir, _ := ghInstallAndAge(t, repos.virtual, ghSkillOnlyInA, ghSourceA)
	for _, version := range []string{"1.2.0", "latest", "v9.9.9", ghOlderCommit[:12]} {
		before := readGhManifest(t, installDir)
		_, err := ghUpdate(t, repos.virtual, ghSkillOnlyInA, "--path="+base, "--version="+version)
		assertErrorContainsAll(t, err, ghNotFound)
		assert.Equal(t, before, readGhManifest(t, installDir), "update --version=%s must not change the install", version)
		assert.FileExists(t, filepath.Join(installDir, "SKILL.md"))
	}

	_, err := ghUpdate(t, repos.virtual, ghSkillOnlyInA, "--path="+base, "--version="+ghOlderCommit)
	require.NoError(t, err)
	// The pin changes from the default branch to the commit.
	assertGitHubInstall(t, installDir, repos.virtual, ghSkillOnlyInA, ghSourceA, ghOlderCommit, ghOlderCommit)
}

// --source takes over: a local install becomes a GitHub install.
func TestAgentSkillsGitHubUpdateSourceOverridesLocal(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	publishLocalSkillVia(t, repos.virtual, ghSkillOnlyInA, "1.0.0", nil)
	base := t.TempDir()
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--version=1.0.0", "--path="+base, "--quiet"))
	installDir := filepath.Join(base, ghSkillOnlyInA)
	require.Empty(t, readGhManifest(t, installDir).Source)

	_, err := ghUpdate(t, repos.virtual, ghSkillOnlyInA, "--path="+base, "--source="+ghSourceA)
	require.NoError(t, err)
	assertGitHubInstall(t, installDir, repos.virtual, ghSkillOnlyInA, ghSourceA, "", "")
}

// A local skill installed through a virtual repository updates to the newest local version.
// The manifest has no source, as the manifest of an older CLI.
func TestAgentSkillsGitHubUpdateLocalSkillThroughVirtual(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	slug := "update-via-virtual-skill"
	publishLocalSkillVia(t, repos.virtual, slug, "1.0.0", nil)
	publishLocalSkillVia(t, repos.virtual, slug, "2.0.0", nil)

	base := t.TempDir()
	require.NoError(t, ghRun(t, "install", slug, "--repo="+repos.virtual, "--version=1.0.0", "--path="+base, "--quiet"))
	installDir := filepath.Join(base, slug)
	data, err := os.ReadFile(ghManifestPath(installDir))
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	delete(raw, "source")
	delete(raw, "requestedRef")
	data, err = json.Marshal(raw)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ghManifestPath(installDir), data, 0600))

	summary, err := ghUpdate(t, repos.virtual, slug, "--path="+base)
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", summary.Version)
	manifest := readGhManifest(t, installDir)
	assert.Equal(t, "2.0.0", manifest.InstalledVersion)
	assert.Empty(t, manifest.Source)
}

// Two sources with the same skill name in one project: update without --source changes each install from the
// source that its own manifest recorded.
func TestAgentSkillsGitHubUpdateTwoSources(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	projectDir := t.TempDir()
	require.NoError(t, ghRun(t, "install", ghSkillShared, "--repo="+repos.virtual, "--source="+ghSourceA, "--harness=cursor", "--project-dir="+projectDir, "--quiet"))
	require.NoError(t, ghRun(t, "install", ghSkillShared, "--repo="+repos.virtual, "--source="+ghSourceB, "--harness=claude-code", "--project-dir="+projectDir, "--quiet"))
	cursorDir := filepath.Join(projectDir, skillProjectRelDir("cursor"), ghSkillShared)
	claudeDir := filepath.Join(projectDir, skillProjectRelDir("claude-code"), ghSkillShared)
	ageGhManifest(t, cursorDir)
	ageGhManifest(t, claudeDir)

	require.NoError(t, ghRun(t, "update", ghSkillShared, "--repo="+repos.virtual, "--harness=cursor,claude-code", "--project-dir="+projectDir, "--quiet"))
	cursor := readGhManifest(t, cursorDir)
	assert.NotEqual(t, ghOlderCommit, cursor.InstalledVersion, "the install of the first source is updated")
	assert.Equal(t, ghSourceA, cursor.Source)
	claude := readGhManifest(t, claudeDir)
	assert.NotEqual(t, ghOlderCommit, claude.InstalledVersion, "the install of the other source is updated from its own source")
	assert.Equal(t, ghSourceB, claude.Source)
}

// Two harness installs with different pins are updated each to its own pin.
func TestAgentSkillsGitHubUpdateDifferentPins(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	projectDir := t.TempDir()
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--source="+ghSourceA, "--version="+ghOlderCommit, "--harness=cursor", "--project-dir="+projectDir, "--quiet"))
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--source="+ghSourceA, "--harness=claude-code", "--project-dir="+projectDir, "--quiet"))
	cursorDir := filepath.Join(projectDir, skillProjectRelDir("cursor"), ghSkillOnlyInA)
	claudeDir := filepath.Join(projectDir, skillProjectRelDir("claude-code"), ghSkillOnlyInA)
	current := readGhManifest(t, claudeDir).InstalledVersion
	ageGhManifest(t, claudeDir)

	require.NoError(t, ghRun(t, "update", ghSkillOnlyInA, "--repo="+repos.virtual, "--harness=cursor,claude-code", "--project-dir="+projectDir, "--quiet"))
	assertGitHubInstall(t, cursorDir, repos.virtual, ghSkillOnlyInA, ghSourceA, ghOlderCommit, ghOlderCommit)
	assertGitHubInstall(t, claudeDir, repos.virtual, ghSkillOnlyInA, ghSourceA, current, "")
}

// Update of a skill that is not installed fails with a failed row. A dry run only reports.
func TestAgentSkillsGitHubUpdateNotInstalled(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	slug := "update-not-installed-skill"
	publishLocalSkillVia(t, repos.virtual, slug, "1.0.0", nil)
	args := []string{"update", slug, "--repo=" + repos.virtual, "--harness=cursor", "--project-dir=" + t.TempDir(), "--quiet", "--format=json"}
	out, err := ghRunOut(t, args...)
	assertErrorContainsAll(t, err, "update failed for all targets")
	summary := parseGhInstallSummary(t, out)
	require.Len(t, summary.Results, 1)
	assert.Equal(t, "failed", summary.Results[0].Status)
	assert.Contains(t, summary.Results[0].Detail, "not installed")

	// A dry run fails too when every target fails, as the real update does.
	_, err = ghRunOut(t, append(args, "--dry-run")...)
	assertErrorContainsAll(t, err, "update failed for all targets")
}

// A GitHub skill that is not installed is reported as not installed, before any server call, and update installs nothing.
func TestAgentSkillsGitHubUpdateGitHubSkillNotInstalled(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	base := t.TempDir()
	out, err := ghRunOut(t, "update", ghSkillOnlyInA, "--repo="+repos.virtual, "--source="+ghSourceA, "--path="+base, "--quiet", "--format=json")
	assertErrorContainsAll(t, err, "update failed for all targets")
	summary := parseGhInstallSummary(t, out)
	require.Len(t, summary.Results, 1)
	assert.Equal(t, "failed", summary.Results[0].Status)
	assert.Contains(t, summary.Results[0].Detail, "not installed")
	assertNothingInstalled(t, base, ghSkillOnlyInA)
}

// ---------------------------------------------------------------------------
// List and search
// ---------------------------------------------------------------------------

// ghHasAllListed accepts the list rows once each skill and source of the sample repositories shows exactly once.
func ghHasAllListed(rows []ghRepoListRow) error {
	for _, want := range []struct{ name, source string }{
		{ghSkillOnlyInA, ghSourceA}, {ghSkillShared, ghSourceA}, {ghSkillShared, ghSourceB}, {ghSkillTagged, ghSourceB},
	} {
		if countRows(rows, func(r ghRepoListRow) bool { return r.Name == want.name && r.Source == "GitHub: "+want.source }) != 1 {
			return fmt.Errorf("list does not show exactly one row of %s from %s yet", want.name, want.source)
		}
	}
	return nil
}

var ghAllCached = []ghCached{
	{ghSkillOnlyInA, ghSourceA, ""}, {ghSkillShared, ghSourceA, ""}, {ghSkillShared, ghSourceB, ""}, {ghSkillTagged, ghSourceB, ghTag},
}

// list --repo on a remote and on a virtual repository: GitHub rows with the source and the full commit, one row per skill
// and source, local skills of a virtual repository without a commit, --filter on the source, --sort-by, and --check-updates.
func TestAgentSkillsGitHubListRemoteAndVirtual(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	cacheAndWaitForSearch(t, repos.virtual, ghAllCached...)
	localSlug := "list-local-member-skill"
	publishLocalSkillVia(t, repos.virtual, localSlug, "1.0.0", nil)

	rows := ghListRepoRows(t, repos.remote, nil, "wait for list --repo remote", ghHasAllListed)
	for _, row := range rows {
		assert.True(t, strings.HasPrefix(row.Source, "GitHub: "), "a remote repository lists GitHub skills only, got %q", row.Source)
		assert.Regexp(t, fullCommitPattern, row.Commit, "every GitHub row shows the full commit of %s", row.Name)
		assert.NotEmpty(t, row.Version)
	}
	tagged := rows[indexOfRow(rows, ghSkillTagged)]
	assert.Equal(t, ghTag, tagged.Version)
	assert.Equal(t, ghTaggedCommit, tagged.Commit)
	assert.Equal(t, 2, countRows(rows, func(r ghRepoListRow) bool { return r.Name == ghSkillShared }), "one row per skill and source")

	rows = ghListRepoRows(t, repos.virtual, nil, "wait for list --repo virtual", func(rows []ghRepoListRow) error {
		if err := ghHasAllListed(rows); err != nil {
			return err
		}
		if countRows(rows, func(r ghRepoListRow) bool { return r.Name == localSlug }) != 1 {
			return fmt.Errorf("list does not show %s yet", localSlug)
		}
		return nil
	})
	local := rows[indexOfRow(rows, localSlug)]
	assert.Equal(t, "Repo: "+repos.virtual, local.Source)
	assert.Equal(t, "1.0.0", local.Version)
	assert.Empty(t, local.Commit, "a local skill has no commit")

	// --filter matches the source, and applies before --limit.
	rows = ghListRepoRows(t, repos.remote, []string{"--filter=" + ghSourceB, "--limit=1"}, "wait for the filtered list", func(rows []ghRepoListRow) error {
		if len(rows) != 1 {
			return fmt.Errorf("want 1 row, got %d", len(rows))
		}
		return nil
	})
	assert.Equal(t, "GitHub: "+ghSourceB, rows[0].Source)
	rows = ghListRepoRows(t, repos.remote, []string{"--filter=" + ghSourceB}, "wait for the filtered list", func(rows []ghRepoListRow) error {
		if len(rows) != 2 { // shared-skill and tagged-skill are cached from source B
			return fmt.Errorf("want 2 rows of %s, got %d", ghSourceB, len(rows))
		}
		return nil
	})
	for _, row := range rows {
		assert.Equal(t, "GitHub: "+ghSourceB, row.Source)
	}

	// --sort-by updated and downloads keep every row (the order itself depends on server data).
	for _, sortBy := range []string{"updated", "downloads"} {
		out, err := ghRunOut(t, "list", "--repo="+repos.remote, "--sort-by="+sortBy, "--format=json")
		require.NoError(t, err, "list --sort-by=%s", sortBy)
		var sorted []ghRepoListRow
		require.NoError(t, json.Unmarshal([]byte(extractJSONPayload(t, out)), &sorted))
		require.NoError(t, ghHasAllListed(sorted), "list --sort-by=%s", sortBy)
	}
	assertErrorContainsAll(t, ghRun(t, "list", "--repo="+repos.remote, "--sort-order=asc"), "--sort-order is not supported with --repo")

	// --check-updates works only with --harness.
	assertErrorContainsAll(t, ghRun(t, "list", "--repo="+repos.remote, "--check-updates"), "--check-updates is only supported with --harness")
}

// list --harness shows the GitHub source of an installed GitHub skill. --check-updates gives status unknown for it.
func TestAgentSkillsGitHubListHarness(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	localSlug := "list-harness-local-skill"
	publishLocalSkillVia(t, repos.virtual, localSlug, "1.0.0", nil)
	projectDir := t.TempDir()
	require.NoError(t, ghRun(t, "install", ghSkillTagged, "--repo="+repos.virtual, "--source="+ghSourceB, "--version="+ghTag, "--harness=cursor", "--project-dir="+projectDir, "--quiet"))
	require.NoError(t, ghRun(t, "install", localSlug, "--repo="+repos.virtual, "--version=1.0.0", "--harness=cursor", "--project-dir="+projectDir, "--quiet"))

	rowsOf := func(extra ...string) (github, local *ghLocalListRow) {
		out, err := ghRunOut(t, append([]string{"list", "--harness=cursor", "--project-dir=" + projectDir, "--format=json"}, extra...)...)
		require.NoError(t, err)
		var rows []ghLocalListRow
		require.NoError(t, json.Unmarshal([]byte(extractJSONPayload(t, out)), &rows))
		require.Len(t, rows, 2)
		for i := range rows {
			switch rows[i].Name {
			case ghSkillTagged:
				github = &rows[i]
			case localSlug:
				local = &rows[i]
			}
		}
		require.NotNil(t, github, "rows: %+v", rows)
		require.NotNil(t, local, "rows: %+v", rows)
		return github, local
	}
	github, local := rowsOf()
	assert.Equal(t, ghSourceB, github.Source)
	assert.Equal(t, ghTag, github.Version, "list shows the label (the tag), not the commit")
	assert.Equal(t, ghTaggedCommit, github.Commit, "the JSON keeps the commit for scripts")
	assert.Equal(t, repos.virtual, github.Repo)
	assert.Empty(t, local.Source, "a local skill has no GitHub source")
	assert.Equal(t, "1.0.0", local.Version)

	github, local = rowsOf("--check-updates")
	assert.Equal(t, "unknown", github.Status, "no semver comparison for a GitHub skill")
	assert.Equal(t, "\u2014", github.RegistryLatest, "no registry latest for a GitHub skill")
	assert.Equal(t, "1.0.0", local.RegistryLatest)
	assert.Equal(t, "current", local.Status)
}

// search on a virtual repository (both sources, local skills), on a remote repository, and without --repo (every repository).
func TestAgentSkillsGitHubSearch(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	cacheAndWaitForSearch(t, repos.virtual, ghAllCached...)
	localSlug := "search-local-member-skill"
	publishLocalSkillVia(t, repos.virtual, localSlug, "1.0.0", nil)

	rows := ghSearchRows(t, []string{ghSkillShared, "--repo=" + repos.virtual}, "wait for search on the virtual repo", func(rows []ghSearchRow) error {
		if countRows(rows, func(r ghSearchRow) bool { return r.Name == ghSkillShared }) != 2 {
			return fmt.Errorf("want 2 rows of %s, got %+v", ghSkillShared, rows)
		}
		return nil
	})
	sources := map[string]bool{}
	for _, row := range rows {
		if row.Name == ghSkillShared {
			sources[row.Source] = true
			assert.Equal(t, repos.virtual, row.Repository)
			assert.Regexp(t, fullCommitPattern, row.Commit)
		}
	}
	assert.Equal(t, map[string]bool{ghSourceA: true, ghSourceB: true}, sources)

	rows = ghSearchRows(t, []string{localSlug, "--repo=" + repos.virtual}, "wait for search to list the local skill", func(rows []ghSearchRow) error {
		if countRows(rows, func(r ghSearchRow) bool { return r.Name == localSlug }) != 1 {
			return fmt.Errorf("search does not list %s yet", localSlug)
		}
		return nil
	})
	local := rows[0]
	for _, row := range rows {
		if row.Name == localSlug {
			local = row
		}
	}
	assert.Equal(t, "1.0.0", local.Version)
	assert.Empty(t, local.Source)
	assert.Empty(t, local.Commit)

	rows = ghSearchRows(t, []string{ghSkillOnlyInA, "--repo=" + repos.remote}, "wait for search on the remote repo", func(rows []ghSearchRow) error {
		if countRows(rows, func(r ghSearchRow) bool { return r.Name == ghSkillOnlyInA }) != 1 {
			return fmt.Errorf("search does not list %s yet", ghSkillOnlyInA)
		}
		return nil
	})
	for _, row := range rows {
		if row.Name == ghSkillOnlyInA {
			assert.Equal(t, repos.remote, row.Repository)
			assert.Equal(t, ghSourceA, row.Source)
			assert.Regexp(t, fullCommitPattern, row.Commit)
			assert.NotEmpty(t, row.Version)
		}
	}

	// Without --repo, a skill cached in a remote repository shows once per repository that holds it.
	rows = ghSearchRows(t, []string{ghSkillTagged}, "wait for search without --repo", func(rows []ghSearchRow) error {
		repositories := map[string]bool{}
		for _, row := range rows {
			if row.Name == ghSkillTagged {
				repositories[row.Repository] = true
			}
		}
		if !repositories[repos.virtual] || !repositories[repos.remote] {
			return fmt.Errorf("want rows from %s and %s, got %+v", repos.virtual, repos.remote, rows)
		}
		return nil
	})
	for _, row := range rows {
		if row.Name == ghSkillTagged {
			assert.Equal(t, ghSourceB, row.Source)
			assert.Equal(t, ghTaggedCommit, row.Commit)
		}
	}
}

// A property search lists local skills only: it finds nothing in a remote repository. --limit and --offset do not work with --prop.
func TestAgentSkillsGitHubSearchProperty(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	cacheAndWaitForSearch(t, repos.remote, ghCached{ghSkillOnlyInA, ghSourceA, ""})
	out, err := ghRunOut(t, "search", ghSkillOnlyInA, "--repo="+repos.remote, "--prop", "--format=json")
	require.NoError(t, err)
	assert.NotContains(t, out, ghSourceA)
	assert.NotContains(t, out, `"name": "`+ghSkillOnlyInA+`"`)

	assertErrorContainsAll(t, ghRun(t, "search", ghSkillOnlyInA, "--repo="+repos.virtual, "--prop", "--limit=5"), "cannot be used with --prop")
}

// ---------------------------------------------------------------------------
// Publish and delete by repository type
// ---------------------------------------------------------------------------

// Publish to a remote repository fails before any upload, and publish to a virtual repository without a default
// deployment repository fails when the server refuses the upload.
func TestAgentSkillsGitHubPublishFails(t *testing.T) {
	repos := setupGitHubTest(t, kindRemote, kindVirtualNoDeploy)
	slug := "publish-fails-skill"
	for _, repo := range []string{repos.remote, repos.virtualNoDeploy} {
		if repo == repos.remote {
			// The CLI reads the class of the repository and does not send the upload.
			assertErrorContainsAll(t, ghRun(t, "publish", createTestSkill(t, slug, "1.0.0"), "--repo="+repo, "--skip-scan"),
				"cannot publish to remote repository '"+repo+"'", "local repository")
		} else {
			// A virtual repository without a default deployment repository answers 405.
			assertErrorContainsAll(t, ghRun(t, "publish", createTestSkill(t, slug, "1.0.0"), "--repo="+repo, "--skip-scan"), "upload failed", "405")
		}
		ghAssertArtifactMissing(t, skillArtifactPath(repo, slug, "1.0.0"))
		ghAssertArtifactMissing(t, skillArtifactPath(repos.local, slug, "1.0.0"))
	}
}

// Publish to a virtual repository stores the skill in the default deployment repository, with build info and properties.
func TestAgentSkillsGitHubPublishToVirtual(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	slug, version := "publish-virtual-skill", "1.0.0"
	buildName, buildNumber := tests.AgentSkillsBuildName+"-virtual", strconv.FormatInt(time.Now().Unix(), 10)
	t.Cleanup(func() { _ = coreBuild.RemoveBuildDir(buildName, buildNumber, "") })
	require.NoError(t, ghRun(t, "publish", createTestSkill(t, slug, version), "--repo="+repos.virtual, "--skip-scan", "--build-name="+buildName, "--build-number="+buildNumber))
	ghAssertArtifactExists(t, skillArtifactPath(repos.local, slug, version))
	ghAssertArtifactMissing(t, skillArtifactPath(repos.remote, slug, version))
	waitForSkillIndexedInRepo(t, repos.virtual, slug, version)

	require.NoError(t, artifactoryCli.Exec("bp", buildName, buildNumber))
	published, found, err := tests.GetBuildInfo(serverDetails, buildName, buildNumber)
	require.NoError(t, err)
	require.True(t, found)
	require.Len(t, published.BuildInfo.Modules, 1)
	module := published.BuildInfo.Modules[0]
	assert.Equal(t, slug, module.Id)
	require.Len(t, module.Artifacts, 1)
	assert.Equal(t, slug+"-"+version+".zip", module.Artifacts[0].Name)
	assert.NotEmpty(t, module.Artifacts[0].Sha256)
	sm, err := artUtils.CreateServiceManager(serverDetails, -1, 0, false)
	require.NoError(t, err)
	props, err := sm.GetItemProps(skillArtifactPath(repos.local, slug, version))
	require.NoError(t, err)
	require.NotNil(t, props)
	assert.Contains(t, props.Properties["build.name"], buildName)
	assert.Contains(t, props.Properties["build.number"], buildNumber)
}

// A GitHub skill cannot be deleted: delete fails before any request (also --dry-run) and the cached skill stays.
func TestAgentSkillsGitHubDeleteOnRemoteFails(t *testing.T) {
	repos := setupGitHubTest(t, kindRemote)
	cacheAndWaitForSearch(t, repos.remote, ghCached{ghSkillTagged, ghSourceB, ghTag})
	for _, args := range [][]string{
		{"delete", ghSkillTagged, "--repo=" + repos.remote, "--version=" + ghTaggedCommit},
		{"delete", ghSkillTagged, "--repo=" + repos.remote, "--version=" + ghTag},
		{"delete", ghSkillTagged, "--repo=" + repos.remote, "--version=" + ghTag, "--dry-run"},
	} {
		out, err := ghRunOut(t, args...)
		require.Error(t, err, "delete %v must fail", args)
		// The CLI reads the class of the repository first: no request is sent, also in a dry run.
		assert.Contains(t, err.Error(), "cannot delete from remote repository '"+repos.remote+"'", "delete of a GitHub skill")
		assert.NotContains(t, err.Error(), "404", "the CLI does not send the delete request")
		assert.NotContains(t, out+err.Error(), "Would delete", "a dry run must not say that it would delete")
	}
	ghListRepoRows(t, repos.remote, nil, "the cached skill stays", func(rows []ghRepoListRow) error {
		if countRows(rows, func(r ghRepoListRow) bool { return r.Name == ghSkillTagged }) != 1 {
			return fmt.Errorf("the cached %s is gone", ghSkillTagged)
		}
		return nil
	})
}

// Delete needs the key of the local repository: the CLI refuses a virtual key before any request.
// After the delete of the local member, the virtual repository does not find the skill.
func TestAgentSkillsGitHubDeleteThroughVirtual(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	slug, version := "delete-via-virtual-skill", "1.0.0"
	publishLocalSkillVia(t, repos.virtual, slug, version, nil)

	assertErrorContainsAll(t, ghRun(t, "delete", slug, "--repo="+repos.virtual, "--version="+version),
		"cannot delete through virtual repository '"+repos.virtual+"'")
	ghAssertSkillExists(t, slug, version)

	require.NoError(t, ghRun(t, "delete", slug, "--repo="+repos.local, "--version="+version))
	ghAssertSkillAbsent(t, slug, version)
	waitForSkillDeindexedInRepo(t, repos.virtual, slug, version)
	base := t.TempDir()
	// The skill is gone and no GitHub source is known for this name, so the CLI gives the plain "not found" error.
	// When the server still lists a GitHub source for the name, the CLI says "has no local versions" and names --source.
	err := ghRun(t, "install", slug, "--repo="+repos.virtual, "--version="+version, "--path="+base, "--quiet")
	require.Error(t, err)
	assert.Condition(t, func() bool {
		msg := err.Error()
		return strings.Contains(msg, "version '"+version+"' not found in repository '"+repos.virtual+"'") ||
			(strings.Contains(msg, "has no local versions in repository '"+repos.virtual+"'") && strings.Contains(msg, "--source owner/repo"))
	}, "unexpected error: %v", err)
	assertNothingInstalled(t, base, slug)
}

// ---------------------------------------------------------------------------
// Repository selection
// ---------------------------------------------------------------------------

// An unknown --repo fails. Without --repo, several repositories fail in quiet mode, and the error lists them:
// read commands count local, remote and virtual repositories, publish counts local and virtual ones.
func TestAgentSkillsGitHubRepoSelectionDiscovery(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)

	base := t.TempDir()
	// The server answers 404 for the unknown repository, and the CLI says that the repository does not exist.
	assertErrorContainsAll(t, ghRun(t, "install", ghSkillOnlyInA, "--repo=no-such-skills-repo-xyz", "--source="+ghSourceA, "--path="+base, "--quiet"),
		"repository 'no-such-skills-repo-xyz' was not found on server")
	assertNothingInstalled(t, base, ghSkillOnlyInA)
	assertErrorContainsAll(t, ghRun(t, "list", "--repo=no-such-skills-repo-xyz"), "repository 'no-such-skills-repo-xyz' was not found on server")
	require.Error(t, ghRun(t, "search", ghSkillOnlyInA, "--repo=no-such-skills-repo-xyz"))

	for _, args := range [][]string{
		{"install", ghSkillOnlyInA, "--source=" + ghSourceA, "--path=" + t.TempDir(), "--quiet"},
		{"update", ghSkillOnlyInA, "--path=" + t.TempDir(), "--quiet"},
		{"delete", ghSkillOnlyInA, "--version=1.0.0"},
	} {
		assertErrorContainsAll(t, ghRun(t, args...), "multiple skills repositories found", repos.local, repos.remote, repos.virtual, envSkillsRepo)
	}

	err := ghRun(t, "publish", createTestSkill(t, "publish-discovery-skill", "1.0.0"), "--skip-scan", "--quiet")
	assertErrorContainsAll(t, err, "multiple skills repositories found", repos.local, repos.virtual)
	assert.NotContains(t, err.Error(), repos.remote, "a remote repository cannot receive skills")
}

// JFROG_SKILLS_REPO selects the repository, and --repo beats it.
func TestAgentSkillsGitHubRepoSelectionEnvAndFlag(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)

	t.Setenv(envSkillsRepo, repos.virtual)
	base := t.TempDir()
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--source="+ghSourceA, "--path="+base, "--quiet"))
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, "", "")

	base = t.TempDir()
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.remote, "--source="+ghSourceA, "--path="+base, "--quiet"))
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.remote, ghSkillOnlyInA, ghSourceA, "", "")
}

// ---------------------------------------------------------------------------
// Evidence
// ---------------------------------------------------------------------------

// A GitHub skill carries no evidence: the check is skipped, so the install works in quiet mode
// even when quiet mode fails on missing evidence. Needs an Artifactory with evidence: only there, a
// CLI that does not skip the check fails this test.
func TestAgentSkillsGitHubEvidenceGitHubSkill(t *testing.T) {
	skipUnlessEvidenceGateEnabled(t)
	repos := setupGitHubTest(t, kindVirtual)
	t.Setenv("JFROG_SKILLS_DISABLE_QUIET_FAILURE", "")
	_, logBuf, previousLog := coretests.RedirectLogOutputToBuffer()
	t.Cleanup(func() { log.SetLogger(previousLog) })
	base, _ := ghInstallPath(t, repos.virtual, ghSkillOnlyInA, "--source="+ghSourceA)
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, "", "")
	assert.Contains(t, logBuf.String(), "Skills from GitHub carry no evidence")
}

// A local skill without evidence fails in quiet mode through a virtual repository too.
// The evidence is looked up in the member repository that holds the skill. Needs an Artifactory with evidence.
func TestAgentSkillsGitHubEvidenceLocalSkillThroughVirtual(t *testing.T) {
	skipUnlessEvidenceGateEnabled(t)
	repos := setupGitHubTest(t, kindVirtual)
	slug := "evidence-virtual-skill"
	publishLocalSkillVia(t, repos.virtual, slug, "1.0.0", nil)
	t.Setenv("JFROG_SKILLS_DISABLE_QUIET_FAILURE", "")
	base := t.TempDir()
	err := ghRun(t, "install", slug, "--repo="+repos.virtual, "--version=1.0.0", "--path="+base, "--quiet")
	assertErrorContainsAll(t, err, "evidence verification failed", repos.local)
	assertNothingInstalled(t, base, slug)
}

// ---------------------------------------------------------------------------
// Flows
// ---------------------------------------------------------------------------

func TestAgentSkillsGitHubFlowInstallListUpdateList(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	projectDir := t.TempDir()
	require.NoError(t, ghRun(t, "install", ghSkillOnlyInA, "--repo="+repos.virtual, "--source="+ghSourceA, "--harness=cursor", "--project-dir="+projectDir, "--quiet"))
	installDir := filepath.Join(projectDir, skillProjectRelDir("cursor"), ghSkillOnlyInA)
	current := readGhManifest(t, installDir).InstalledVersion
	listInstalled := func() ghLocalListRow {
		out, err := ghRunOut(t, "list", "--harness=cursor", "--project-dir="+projectDir, "--format=json")
		require.NoError(t, err)
		var rows []ghLocalListRow
		require.NoError(t, json.Unmarshal([]byte(extractJSONPayload(t, out)), &rows))
		require.Len(t, rows, 1)
		return rows[0]
	}
	label := readGhManifest(t, installDir).InstalledLabel
	require.NotEmpty(t, label)
	row := listInstalled()
	assert.Equal(t, ghSkillOnlyInA, row.Name)
	assert.Equal(t, label, row.Version, "list shows the label")
	assert.Equal(t, current, row.Commit)
	assert.Equal(t, ghSourceA, row.Source)

	ageGhManifest(t, installDir)
	assert.Equal(t, ghOlderCommit, listInstalled().Version, "an install without a label shows its commit")
	require.NoError(t, ghRun(t, "update", ghSkillOnlyInA, "--repo="+repos.virtual, "--harness=cursor", "--project-dir="+projectDir, "--quiet"))
	row = listInstalled()
	assert.Equal(t, label, row.Version, "after update, list shows the label of the new commit")
	assert.Equal(t, current, row.Commit)
	assert.Equal(t, ghSourceA, row.Source)
}

func TestAgentSkillsGitHubFlowLocalThenGitHub(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	slug := "flow-local-skill"
	publishLocalSkillVia(t, repos.virtual, slug, "1.0.0", nil)
	projectDir := t.TempDir()
	require.NoError(t, ghRun(t, "install", slug, "--repo="+repos.virtual, "--version=1.0.0", "--harness=cursor", "--project-dir="+projectDir, "--quiet"))
	require.NoError(t, ghRun(t, "install", ghSkillTagged, "--repo="+repos.virtual, "--source="+ghSourceB, "--version="+ghTag, "--harness=cursor", "--project-dir="+projectDir, "--quiet"))
	skillsDir := filepath.Join(projectDir, skillProjectRelDir("cursor"))
	local := readGhManifest(t, filepath.Join(skillsDir, slug))
	assert.Equal(t, "1.0.0", local.InstalledVersion)
	assert.Empty(t, local.Source)
	assertGitHubInstall(t, filepath.Join(skillsDir, ghSkillTagged), repos.virtual, ghSkillTagged, ghSourceB, ghTaggedCommit, ghTag)
}

// A pipeline: quiet mode, the source and the tag are fixed, nothing is asked, and the result is the same every time.
// The commit that list shows is a value that install accepts.
func TestAgentSkillsGitHubFlowCI(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	t.Setenv("CI", "true")
	for i := 0; i < 2; i++ {
		base, summary := ghInstallPath(t, repos.virtual, ghSkillTagged, "--source="+ghSourceB, "--version="+ghTag)
		assertGitHubInstall(t, filepath.Join(base, ghSkillTagged), repos.virtual, ghSkillTagged, ghSourceB, ghTaggedCommit, ghTag)
		assert.Equal(t, ghTaggedCommit, summary.Commit)
	}

	commit := ghGetCommitFromList(t, repos.virtual, ghSkillTagged, ghSourceB)
	require.Regexp(t, fullCommitPattern, commit)
	assert.Equal(t, ghTaggedCommit, commit)
	base, _ := ghInstallPath(t, repos.virtual, ghSkillTagged, "--source="+ghSourceB, "--version="+commit)
	assertGitHubInstall(t, filepath.Join(base, ghSkillTagged), repos.virtual, ghSkillTagged, ghSourceB, commit, commit)
}

// ---------------------------------------------------------------------------
// Waiting for server changes
// ---------------------------------------------------------------------------

// The label that list, search and install show (the tag, or 0.0.0-<time>-<sha12>) is accepted by --version.
// The CLI sends it in the tag parameter. It installs the same commit, and requestedRef holds the label.
func TestAgentSkillsGitHubInstallByLabel(t *testing.T) {
	repos := setupGitHubTest(t, kindVirtual)
	base, first := ghInstallPath(t, repos.virtual, ghSkillOnlyInA, "--source="+ghSourceA, "--version="+ghOlderCommit)
	require.NotEmpty(t, first.Version)
	label := first.Version
	require.NotEqual(t, ghOlderCommit, label, "the label must differ from the full commit, or the second install tests nothing new")
	// The label is a Git tag or 0.0.0-<yyyymmddhhmmss>-<sha12>. It is never a 40-character commit.
	require.Regexp(t, `^(0\.0\.0-\d{14}-[0-9a-f]{12}|v?\d+\.\d+\.\d+[0-9A-Za-z.+-]*)$`, label, "the label must have the form of a tag or a generated version")
	manifest := assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, ghOlderCommit, ghOlderCommit)
	assert.Equal(t, label, manifest.InstalledLabel)

	base, second := ghInstallPath(t, repos.virtual, ghSkillOnlyInA, "--source="+ghSourceA, "--version="+label)
	assertGitHubInstall(t, filepath.Join(base, ghSkillOnlyInA), repos.virtual, ghSkillOnlyInA, ghSourceA, ghOlderCommit, label)
	assert.Equal(t, label, second.Version)
	assert.Equal(t, ghOlderCommit, second.Commit)
}
