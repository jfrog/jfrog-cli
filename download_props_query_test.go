package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jfrog/jfrog-cli-core/v2/utils/coreutils"
	"github.com/jfrog/jfrog-cli/inttestutils"
	"github.com/jfrog/jfrog-cli/utils/tests"
	"github.com/jfrog/jfrog-client-go/utils/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RTECO-1596: a plain download must not include "property" in its main AQL query, because Artifactory then joins the
// item properties table, which can be very slow on large Oracle instances. The symlink properties are fetched by a
// separate query, so symlinks are still restored.

var (
	aqlQueryPattern       = regexp.MustCompile(`items\.find\(.*`)
	storageRequestPattern = regexp.MustCompile(`Sending HTTP GET request to: (\S*/api/storage/\S+)`)
)

const (
	symlinkTreePath  = "bi/public_keys"
	symlinkPropsAql  = `"@symlink.dest"`
	includePropsAql  = `"property"`
	symlinkTreeProps = "team=ecosystem;owner=cli"
)

// The requests a command sent, in order.
type sentRequests struct {
	// The AQL queries.
	queries []string
	// The storage API GET URLs (the symlink properties requests).
	storageGets []string
	// The command's log.
	log string
}

// Runs the command with a DEBUG logger and returns the requests it sent, read from the jfrog-client-go debug log lines
// "Searching Artifactory using AQL query:" and "Sending HTTP GET request to:". If that log text changes, these tests
// fail rather than pass silently. The log is printed if the test fails.
// It replaces the global logger, so tests that use it must never call t.Parallel().
func execAndCaptureAql(t *testing.T, args ...string) (sentRequests, error) {
	previousLog := log.Logger
	defer log.SetLogger(previousLog)
	buffer := &bytes.Buffer{}
	debugLog := log.NewLogger(log.DEBUG, nil)
	debugLog.SetOutputWriter(buffer)
	debugLog.SetLogsWriter(buffer, 0)
	log.SetLogger(debugLog)

	err := artifactoryCli.Exec(args...)
	commandLog := buffer.String()
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("jf rt %s log:\n%s", strings.Join(args, " "), commandLog)
		}
	})
	requests := sentRequests{log: commandLog}
	for _, line := range strings.Split(commandLog, "\n") {
		if query := aqlQueryPattern.FindString(line); query != "" {
			requests.queries = append(requests.queries, strings.TrimSpace(query))
		}
		if match := storageRequestPattern.FindStringSubmatch(line); match != nil {
			requests.storageGets = append(requests.storageGets, match[1])
		}
	}
	return requests, err
}

// Asserts that the only storage API request sent is for the symlink properties of the item <symlinkTreePath>/name.
func assertOnlySymlinkPropsRequest(t *testing.T, requests sentRequests, name string) {
	if assert.Len(t, requests.storageGets, 1, "expected one symlink properties request: %v", requests.storageGets) {
		assert.Contains(t, requests.storageGets[0], "/api/storage/"+tests.RtRepo1+"/"+symlinkTreePath+"/"+name+"?properties=")
	}
}

// Runs the command from dir. Older clients resolve a relative symlink target against the working directory when
// validating it, newer ones against the link directory. Running from the link directory works with both.
// It changes the process working directory, so tests that use it must never call t.Parallel().
func execAndCaptureAqlInDir(t *testing.T, dir string, args ...string) (sentRequests, error) {
	wd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	defer func() {
		require.NoError(t, os.Chdir(wd))
	}()
	return execAndCaptureAql(t, args...)
}

// Uploads a tree like the one in RTECO-1596 to <repo>/bi/public_keys:
// key1.pem, key2.pem, archive/key3.pem, notes.txt (with properties), and 'link', a symlink to key1.pem.
// The symlink target is relative, because newer clients only restore symlinks that stay inside the download directory.
func uploadSymlinkTree(t *testing.T, extraArgs ...string) {
	localDir := uploadTreeWithoutSymlinks(t, extraArgs...)
	require.NoError(t, os.Symlink("key1.pem", filepath.Join(localDir, "link")))
	runRt(t, append([]string{"u", filepath.Join(localDir, "link"), tests.RtRepo1 + "/" + symlinkTreePath + "/", "--flat", "--symlinks"}, extraArgs...)...)
}

// Uploads the files of the tree, without the symlink, and returns the local directory that holds them.
func uploadTreeWithoutSymlinks(t *testing.T, extraArgs ...string) string {
	localDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(localDir, "archive"), 0755))
	for name, content := range map[string]string{"key1.pem": "key1", "key2.pem": "key2", "archive/key3.pem": "key3", "notes.txt": "notes"} {
		require.NoError(t, os.WriteFile(filepath.Join(localDir, name), []byte(content), 0644))
	}
	target := tests.RtRepo1 + "/" + symlinkTreePath + "/"
	runRt(t, append([]string{"u", filepath.Join(localDir, "key*.pem"), target, "--flat"}, extraArgs...)...)
	runRt(t, append([]string{"u", filepath.Join(localDir, "archive", "key3.pem"), target + "archive/", "--flat"}, extraArgs...)...)
	runRt(t, append([]string{"u", filepath.Join(localDir, "notes.txt"), target, "--flat", "--target-props=" + symlinkTreeProps}, extraArgs...)...)
	return localDir
}

func assertFlatSymlinkTreeDownloaded(t *testing.T, outDir string) {
	for _, name := range []string{"key1.pem", "key2.pem", "key3.pem", "notes.txt"} {
		assert.FileExists(t, filepath.Join(outDir, name))
	}
	validateSymLink(filepath.Join(outDir, "link"), filepath.Join(outDir, "key1.pem"), t)
}

func TestDownloadMainAqlDoesNotIncludeProperties(t *testing.T) {
	if coreutils.IsWindows() {
		t.Skip("Running on windows, skipping...")
	}
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()
	uploadSymlinkTree(t)
	pattern := tests.RtRepo1 + "/" + symlinkTreePath + "/"

	flatOut := filepath.Join(tests.Out, "flat") + string(filepath.Separator)
	flat, err := execAndCaptureAql(t, "dl", pattern, flatOut, "--flat")
	require.NoError(t, err)
	flatQueries := flat.queries
	require.Len(t, flatQueries, 2, "expected the main query and the symlink properties query")
	assert.NotContains(t, flatQueries[0], includePropsAql, "the main query must not include the item properties")
	assert.Contains(t, flatQueries[1], symlinkPropsAql)
	// The symlink items query doesn't join the properties table either, and keeps the checksums of the 0-byte links.
	assert.NotContains(t, flatQueries[1], includePropsAql)
	assert.Contains(t, flatQueries[1], `"actual_sha1"`)
	assertOnlySymlinkPropsRequest(t, flat, "link")
	assertFlatSymlinkTreeDownloaded(t, flatOut)

	// --flat only changes where files are written locally, not the queries.
	treeOut := filepath.Join(tests.Out, "tree") + string(filepath.Separator)
	tree, err := execAndCaptureAql(t, "dl", pattern, treeOut)
	require.NoError(t, err)
	assert.Equal(t, flat.queries, tree.queries)
	assert.Equal(t, flat.storageGets, tree.storageGets)
	assert.FileExists(t, filepath.Join(treeOut, symlinkTreePath, "archive", "key3.pem"))
	validateSymLink(filepath.Join(treeOut, symlinkTreePath, "link"), filepath.Join(treeOut, symlinkTreePath, "key1.pem"), t)
}

func TestDownloadValidateSymlinksWithSeparatePropsQuery(t *testing.T) {
	if coreutils.IsWindows() {
		t.Skip("Running on windows, skipping...")
	}
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()
	uploadSymlinkTree(t)
	pattern := tests.RtRepo1 + "/" + symlinkTreePath + "/link"

	// Only the link is downloaded, so its target is created locally first.
	validOut := createDirWithSymlinkTarget(t, "valid", "key1")
	requests, err := execAndCaptureAqlInDir(t, validOut, "dl", pattern, validOut+string(filepath.Separator), "--flat", "--validate-symlinks")
	require.NoError(t, err)
	queries := requests.queries
	require.Len(t, queries, 2)
	assert.NotContains(t, queries[0], includePropsAql)
	assertOnlySymlinkPropsRequest(t, requests, "link")
	validateSymLink(filepath.Join(validOut, "link"), filepath.Join(validOut, "key1.pem"), t)

	// symlink.destsha1 still reaches the CLI: a changed target fails the validation.
	changedOut := createDirWithSymlinkTarget(t, "changed", "changed")
	changed, err := execAndCaptureAqlInDir(t, changedOut, "dl", pattern, changedOut+string(filepath.Separator), "--flat", "--validate-symlinks")
	assertSymlinkValidationFailed(t, changed, err)
}

// With --limit the symlink properties are also fetched separately. Both symlink.dest and symlink.destsha1 must reach
// the CLI, so --validate-symlinks also works with --limit.
func TestDownloadValidateSymlinksWithLimit(t *testing.T) {
	if coreutils.IsWindows() {
		t.Skip("Running on windows, skipping...")
	}
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()
	uploadSymlinkTree(t)
	pattern := tests.RtRepo1 + "/" + symlinkTreePath + "/link"

	validOut := createDirWithSymlinkTarget(t, "limit-valid", "key1")
	requests, err := execAndCaptureAqlInDir(t, validOut, "dl", pattern, validOut+string(filepath.Separator), "--flat", "--validate-symlinks", "--limit=1")
	require.NoError(t, err)
	queries := requests.queries
	require.Len(t, queries, 2)
	assert.Contains(t, queries[0], ".limit(1)")
	assert.NotContains(t, queries[0], includePropsAql)
	assert.Contains(t, queries[1], symlinkPropsAql)
	assert.NotContains(t, queries[1], includePropsAql)
	assertOnlySymlinkPropsRequest(t, requests, "link")
	validateSymLink(filepath.Join(validOut, "link"), filepath.Join(validOut, "key1.pem"), t)

	// symlink.destsha1 reaches the CLI: a changed target fails the validation.
	changedOut := createDirWithSymlinkTarget(t, "limit-changed", "changed")
	changed, err := execAndCaptureAqlInDir(t, changedOut, "dl", pattern, changedOut+string(filepath.Separator), "--flat", "--validate-symlinks", "--limit=1")
	assertSymlinkValidationFailed(t, changed, err)
}

// With --limit, only the symlinks that are downloaded get a properties request, not all the symlinks the spec finds.
func TestDownloadWithLimitRequestsOnlyDownloadedSymlinks(t *testing.T) {
	if coreutils.IsWindows() {
		t.Skip("Running on windows, skipping...")
	}
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()
	uploadSymlinkTree(t)

	// Sorted by name, the first file is key1.pem, so the link is found by the symlink query but not downloaded.
	outDir := filepath.Join(tests.Out, "limit")
	requests, err := execAndCaptureAql(t, "dl", tests.RtRepo1+"/"+symlinkTreePath+"/", outDir+string(filepath.Separator), "--flat", "--sort-by=name", "--limit=1")
	require.NoError(t, err)
	require.Len(t, requests.queries, 2)
	assert.Contains(t, requests.queries[1], symlinkPropsAql)
	assert.Empty(t, requests.storageGets)
	entries, err := os.ReadDir(outDir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "key1.pem", entries[0].Name())
}

// The CLI reports a failed download with a general error, so the cause is checked in its log: the download must fail
// because the checksum in symlink.destsha1 doesn't match the target, not for another reason.
func assertSymlinkValidationFailed(t *testing.T, requests sentRequests, err error) {
	assert.Error(t, err)
	assert.Contains(t, requests.log, "symlink validation failed for target")
}

// Creates tests.Out/<dir> with key1.pem, the symlink target, and returns the directory's absolute path.
func createDirWithSymlinkTarget(t *testing.T, dir, content string) string {
	absDir, err := filepath.Abs(filepath.Join(tests.Out, dir))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(absDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(absDir, "key1.pem"), []byte(content), 0644))
	return absDir
}

func TestDownloadByBuildKeepsPropertiesInMainAql(t *testing.T) {
	if coreutils.IsWindows() {
		t.Skip("Running on windows, skipping...")
	}
	initArtifactoryTest(t, "")
	buildNumber := "1596"
	defer func() {
		inttestutils.DeleteBuild(serverDetails.ArtifactoryUrl, tests.RtBuildName1, artHttpDetails)
		cleanArtifactoryTest()
	}()
	uploadSymlinkTree(t, "--build-name="+tests.RtBuildName1, "--build-number="+buildNumber)
	runRt(t, "bp", tests.RtBuildName1, buildNumber)

	pattern := tests.RtRepo1 + "/" + symlinkTreePath + "/"
	build := "--build=" + tests.RtBuildName1 + "/" + buildNumber

	// Build search: not changed by RTECO-1596. Its query keeps the item properties, no symlink query is sent, and the
	// symlinks are still restored.
	buildOut := filepath.Join(tests.Out, "build") + string(filepath.Separator)
	buildRequests, err := execAndCaptureAql(t, "dl", pattern, buildOut, "--flat", build)
	require.NoError(t, err)
	buildQueries := buildRequests.queries
	assert.Empty(t, buildRequests.storageGets)
	assert.True(t, containsQuery(buildQueries, includePropsAql), "expected a query that includes the item properties: %v", buildQueries)
	assert.False(t, containsQuery(buildQueries, symlinkPropsAql), "expected no symlink properties query: %v", buildQueries)
	assertFlatSymlinkTreeDownloaded(t, buildOut)

	// A pattern with a build and a props filter is searched by pattern and then filtered by build. The build filter
	// reads the build properties of the results, so the main query keeps the properties and no symlink query is sent.
	filteredOut := filepath.Join(tests.Out, "filtered") + string(filepath.Separator)
	requests, err := execAndCaptureAql(t, "dl", pattern, filteredOut, "--flat", build, "--exclude-props=team=ecosystem")
	require.NoError(t, err)
	queries := requests.queries
	assert.Empty(t, requests.storageGets)
	assert.True(t, containsQuery(queries, includePropsAql), "expected a query that includes the item properties: %v", queries)
	assert.False(t, containsQuery(queries, symlinkPropsAql), "expected no symlink properties query: %v", queries)
	for _, name := range []string{"key1.pem", "key2.pem", "key3.pem"} {
		assert.FileExists(t, filepath.Join(filteredOut, name))
	}
	assert.NoFileExists(t, filepath.Join(filteredOut, "notes.txt"))
	validateSymLink(filepath.Join(filteredOut, "link"), filepath.Join(filteredOut, "key1.pem"), t)
}

func containsQuery(queries []string, part string) bool {
	for _, query := range queries {
		if strings.Contains(query, part) {
			return true
		}
	}
	return false
}

func TestDownloadWithPropsFilterAndSymlink(t *testing.T) {
	if coreutils.IsWindows() {
		t.Skip("Running on windows, skipping...")
	}
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()
	uploadSymlinkTree(t)

	// tests.Out also holds the CLI home directory in CI, so download to a subdirectory.
	outDir := filepath.Join(tests.Out, "props")
	requests, err := execAndCaptureAql(t, "dl", tests.RtRepo1+"/"+symlinkTreePath+"/", outDir+string(filepath.Separator), "--flat", "--props=team=ecosystem")
	require.NoError(t, err)
	queries := requests.queries
	require.Len(t, queries, 2)
	// The link doesn't have the props, so it isn't downloaded and its properties aren't requested.
	assert.Empty(t, requests.storageGets)
	assert.Contains(t, queries[0], `"@team"`, "the props filter stays in the search criteria")
	assert.NotContains(t, queries[0], includePropsAql)

	entries, err := os.ReadDir(outDir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "notes.txt", entries[0].Name())
}

func TestDownloadSpecWithSymlink(t *testing.T) {
	if coreutils.IsWindows() {
		t.Skip("Running on windows, skipping...")
	}
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()
	uploadSymlinkTree(t)

	// tests.Out also holds the CLI home directory in CI, so download to a subdirectory.
	out, err := filepath.Abs(filepath.Join(tests.Out, "spec"))
	require.NoError(t, err)
	spec := `{"files":[{"pattern":"` + tests.RtRepo1 + "/" + symlinkTreePath + `/*","target":"` + filepath.ToSlash(out) + `/","flat":"true"}]}`
	requests, err := execAndCaptureAql(t, "dl", "--spec="+writeDownloadSpec(t, spec))
	require.NoError(t, err)
	queries := requests.queries
	require.Len(t, queries, 2)
	assert.NotContains(t, queries[0], includePropsAql)
	assert.Contains(t, queries[1], symlinkPropsAql)
	assertOnlySymlinkPropsRequest(t, requests, "link")
	assertFlatSymlinkTreeDownloaded(t, out)
}

// A spec with an "aql" body is searched by a different entry point, which also fetches the symlink properties separately.
func TestDownloadAqlSpecWithSymlink(t *testing.T) {
	if coreutils.IsWindows() {
		t.Skip("Running on windows, skipping...")
	}
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()
	uploadSymlinkTree(t)

	out, err := filepath.Abs(filepath.Join(tests.Out, "aql"))
	require.NoError(t, err)
	spec := `{"files":[{"aql":{"items.find":{"repo":"` + tests.RtRepo1 + `","path":{"$match":"` + symlinkTreePath + `*"},"type":"file"}},` +
		`"target":"` + filepath.ToSlash(out) + `/","flat":"true"}]}`
	requests, err := execAndCaptureAql(t, "dl", "--spec="+writeDownloadSpec(t, spec))
	require.NoError(t, err)
	queries := requests.queries
	require.Len(t, queries, 2, "expected the main query and the symlink properties query")
	assert.NotContains(t, queries[0], includePropsAql)
	assert.Contains(t, queries[1], symlinkPropsAql)
	assert.NotContains(t, queries[1], includePropsAql)
	assertOnlySymlinkPropsRequest(t, requests, "link")
	assertFlatSymlinkTreeDownloaded(t, out)
}

// A symlink to a directory has symlink.dest but no symlink.destsha1. It is restored, and --validate-symlinks skips it.
func TestDownloadDirectorySymlink(t *testing.T) {
	if coreutils.IsWindows() {
		t.Skip("Running on windows, skipping...")
	}
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()
	localDir := uploadTreeWithoutSymlinks(t)
	require.NoError(t, os.Symlink("archive", filepath.Join(localDir, "archive-link")))
	runRt(t, "u", filepath.Join(localDir, "archive-link"), tests.RtRepo1+"/"+symlinkTreePath+"/", "--flat", "--symlinks")

	out := filepath.Join(tests.Out, "dir-link")
	requests, err := execAndCaptureAql(t, "dl", tests.RtRepo1+"/"+symlinkTreePath+"/", out+string(filepath.Separator), "--validate-symlinks")
	require.NoError(t, err)
	require.Len(t, requests.queries, 2)
	assert.NotContains(t, requests.queries[0], includePropsAql)
	assertOnlySymlinkPropsRequest(t, requests, "archive-link")
	treeDir := filepath.Join(out, symlinkTreePath)
	assert.FileExists(t, filepath.Join(treeDir, "archive", "key3.pem"))
	validateSymLink(filepath.Join(treeDir, "archive-link"), filepath.Join(treeDir, "archive"), t)
}

// The common case: a tree uploaded without --symlinks. The symlink query finds nothing, no properties request is sent,
// and the results of the main query are downloaded as they are.
func TestDownloadTreeWithoutSymlinks(t *testing.T) {
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()
	uploadTreeWithoutSymlinks(t)

	outDir := filepath.Join(tests.Out, "no-links")
	requests, err := execAndCaptureAql(t, "dl", tests.RtRepo1+"/"+symlinkTreePath+"/", outDir+string(filepath.Separator), "--flat")
	require.NoError(t, err)
	require.Len(t, requests.queries, 2, "expected the main query and the symlink properties query")
	assert.NotContains(t, requests.queries[0], includePropsAql)
	assert.Contains(t, requests.queries[1], symlinkPropsAql)
	assert.Empty(t, requests.storageGets)
	var names []string
	entries, err := os.ReadDir(outDir)
	require.NoError(t, err)
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	assert.ElementsMatch(t, []string{"key1.pem", "key2.pem", "key3.pem", "notes.txt"}, names)
}

func writeDownloadSpec(t *testing.T, spec string) string {
	specFile := filepath.Join(t.TempDir(), "download-spec.json")
	require.NoError(t, os.WriteFile(specFile, []byte(spec), 0644))
	return specFile
}

// When the main query finds nothing, the symlink properties query is skipped.
func TestDownloadNoMatchesSendsOnlyMainQuery(t *testing.T) {
	initArtifactoryTest(t, "")
	defer cleanArtifactoryTest()

	outDir := filepath.Join(tests.Out, "none")
	requests, err := execAndCaptureAql(t, "dl", tests.RtRepo1+"/does/not/exist/", outDir+string(filepath.Separator), "--flat")
	require.NoError(t, err)
	queries := requests.queries
	assert.Empty(t, requests.storageGets)
	require.Len(t, queries, 1, "expected only the main query: %v", queries)
	assert.NotContains(t, queries[0], includePropsAql)
	assert.NoDirExists(t, outDir)
}
