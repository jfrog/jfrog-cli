package main

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jfrog/build-info-go/entities"
	coreContainer "github.com/jfrog/jfrog-cli-artifactory/artifactory/commands/container"
	"github.com/jfrog/jfrog-cli-artifactory/artifactory/commands/generic"
	container "github.com/jfrog/jfrog-cli-artifactory/artifactory/commands/ocicontainer"
	tests2 "github.com/jfrog/jfrog-cli-artifactory/utils/tests"
	"github.com/jfrog/jfrog-cli-core/v2/artifactory/utils"
	"github.com/jfrog/jfrog-cli-core/v2/common/spec"
	xrayutils "github.com/jfrog/jfrog-cli-core/v2/utils/xray"
	"github.com/jfrog/jfrog-cli/inttestutils"
	"github.com/jfrog/jfrog-cli/utils/tests"
	"github.com/jfrog/jfrog-client-go/artifactory"
	"github.com/jfrog/jfrog-client-go/artifactory/services"
	clientUtils "github.com/jfrog/jfrog-client-go/utils"
	xrayServicesUtils "github.com/jfrog/jfrog-client-go/xray/services/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The base image of the pushed images. It has many known vulnerabilities, so the policy below keeps blocking the
// download of the pushed images also after Xray scans them.
const xrayBlockBaseImage = "debian:stretch-slim"

// The environment of a test of 'jf docker push' to a repository whose Xray watch blocks downloads.
type xrayBlockTestEnv struct {
	repo            string
	registryHost    string
	baseImage       string
	buildName       string
	servicesManager artifactory.ArtifactoryServicesManager
}

// TestContainerPushBuildInfoOnXrayBlock pushes images to a repository with an Xray watch whose policy blocks the
// download of unscanned and vulnerable artifacts. Right after a push, the pushed manifest can't be downloaded, so the
// build-info can't be read from it. Without the --skip-build-info-on-xray-block flag, the build-info is created from
// Artifactory search results instead. With the flag, the build-info is skipped.
// It needs an Xray, so it runs only with both '-test.docker' and '-test.xray'.
func TestContainerPushBuildInfoOnXrayBlock(t *testing.T) {
	if !*tests.TestDocker || !*tests.TestXray {
		t.Skip("Skipping test. To run it, add the '-test.docker=true' and '-test.xray=true' options.")
	}
	initNativeDockerWithArtTest(t)
	env := setupXrayBlockTestEnv(t)

	t.Run("single manifest", func(t *testing.T) {
		buildNumber := "single"
		imageTag := env.buildImage(t, "single", "--provenance=false")
		require.NoError(t, env.push(imageTag, buildNumber, false))
		env.assertManifestBlocked(t, imageTag, container.ManifestJsonFile)

		modules := env.publishAndGetModules(t, buildNumber)
		require.Len(t, modules, 1)
		module := modules[0]
		assert.Equal(t, entities.Docker, module.Type)
		imageId := moduleProperty(t, module, "docker.image.id")
		env.assertImageArtifacts(t, module, imageTag, imageId)
		env.assertBuildPropertiesSet(t, buildNumber)
	})

	t.Run("manifest list", func(t *testing.T) {
		if !dockerUsesContainerdImageStore(t) {
			t.Skip("Skipping test. A local manifest list needs Docker's containerd image store.")
		}
		buildNumber := "list"
		// '--provenance=mode=min' adds an attestation manifest, so the local image is an index.
		imageTag := env.buildImage(t, "list", "--provenance=mode=min")
		require.NoError(t, env.push(imageTag, buildNumber, false))
		env.assertManifestBlocked(t, imageTag, container.FatManifestJsonFile)

		modules := env.publishAndGetModules(t, buildNumber)
		require.Len(t, modules, 2, "expected the list module and the local platform module. Attestations aren't in the build-info, as list.manifest.json can't be read")
		module := path.Base(imageTag)
		assert.Equal(t, module, modules[0].Id)
		assert.Equal(t, []string{container.FatManifestJsonFile}, artifactsNames(modules[0]))
		assertArtifactsChecksums(t, modules[0])
		output, err := exec.Command("docker", "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", imageTag).Output()
		require.NoError(t, err)
		assert.Equal(t, path.Join(strings.TrimSpace(string(output)), module), modules[1].Id)
		env.assertImageArtifacts(t, modules[1], imageTag, "")
		env.assertBuildPropertiesSet(t, buildNumber)
	})

	// Artifactory keeps in a tag folder the blobs of earlier pushes of the tag. Then the layers of the image can't be told,
	// and the push fails with an error that names the flag that skips the build-info. Pushing the tag twice doesn't give this reliably, as Xray doesn't always
	// block the download of a manifest that replaces a scanned one. So a blob is uploaded to the tag folder before the push.
	t.Run("tag folder with a blob of an earlier push", func(t *testing.T) {
		imageTag := env.buildImage(t, "earlier-blob", "--provenance=false")
		earlierBlob := filepath.Join(t.TempDir(), "blob")
		require.NoError(t, os.WriteFile(earlierBlob, []byte("a blob of an earlier push"), 0644)) //#nosec G703 -- test code, path built from a test temp dir
		tagFolder := path.Dir(env.manifestPath(imageTag, container.ManifestJsonFile))
		runRt(t, "upload", earlierBlob, path.Join(tagFolder, "sha256__"+strings.Repeat("0", 64)))

		err := env.push(imageTag, "earlier-blob", false)
		env.assertManifestBlocked(t, imageTag, container.ManifestJsonFile)
		require.Error(t, err)
		assert.Contains(t, err.Error(), coreContainer.SkipBuildInfoOnXrayBlockFlag)
	})

	// With the flag, the build-info is skipped even when it could be created from the search results: the push succeeds,
	// and the published build has no docker module.
	t.Run("skip flag", func(t *testing.T) {
		buildNumber := "skip"
		imageTag := env.buildImage(t, "skip", "--provenance=false")
		require.NoError(t, env.push(imageTag, buildNumber, true))
		env.assertManifestBlocked(t, imageTag, container.ManifestJsonFile)
		assert.Empty(t, env.publishAndGetModules(t, buildNumber))
	})
}

// Create a docker repository with Xray indexing, and an Xray watch on it with a policy that blocks the download of
// unscanned artifacts and of artifacts with a vulnerability of any severity. Wait until Xray blocks a pushed image.
func setupXrayBlockTestEnv(t *testing.T) *xrayBlockTestEnv {
	suffix := strconv.FormatInt(time.Now().Unix(), 10)
	env := &xrayBlockTestEnv{
		repo:         "cli-docker-xray-block-" + suffix,
		registryHost: *tests.ContainerRegistry,
		buildName:    tests.DockerBuildName + "-xray-block",
	}
	if parsedURL, err := url.Parse(env.registryHost); err == nil && parsedURL.Host != "" {
		env.registryHost = parsedURL.Host
	}
	env.baseImage = path.Join(env.registryHost, tests.OciRemoteRepo, xrayBlockBaseImage)
	var err error
	env.servicesManager, err = utils.CreateServiceManager(serverDetails, -1, 0, false)
	require.NoError(t, err)

	xrayIndex := true
	repoParams := services.LocalRepositoryBaseParams{}
	repoParams.Key = env.repo
	repoParams.Rclass = "local"
	repoParams.PackageType = "docker"
	repoParams.XrayIndex = &xrayIndex
	require.NoError(t, env.servicesManager.CreateLocalRepositoryWithParams(repoParams))
	t.Cleanup(func() {
		assert.NoError(t, env.servicesManager.DeleteRepository(env.repo))
		inttestutils.DeleteBuild(serverDetails.ArtifactoryUrl, env.buildName, artHttpDetails)
	})

	xrayDetails := *serverDetails
	xrayDetails.XrayUrl = clientUtils.AddTrailingSlashIfNeeded(*tests.JfrogUrl) + tests.XrayEndpoint
	xrayManager, err := xrayutils.CreateXrayServiceManager(&xrayDetails)
	require.NoError(t, err)

	block := true
	policyName, watchName := env.repo+"-policy", env.repo+"-watch"
	policyParams := xrayServicesUtils.NewPolicyParams()
	policyParams.Name = policyName
	policyParams.Type = xrayServicesUtils.Security
	policyParams.Description = "jfrog-cli e2e: block the download of unscanned and vulnerable docker images"
	policyParams.Rules = []xrayServicesUtils.PolicyRule{{
		Name:     "any-severity",
		Priority: 1,
		Criteria: *xrayServicesUtils.CreateSeverityPolicyCriteria(xrayServicesUtils.Low, false),
		Actions:  &xrayServicesUtils.PolicyAction{BlockDownload: xrayServicesUtils.PolicyBlockDownload{Active: &block, Unscanned: &block}},
	}}
	require.NoError(t, xrayManager.CreatePolicy(policyParams))
	t.Cleanup(func() { assert.NoError(t, xrayManager.DeletePolicy(policyName)) })

	watchParams := xrayServicesUtils.NewWatchParams()
	watchParams.Name = watchName
	watchParams.Active = true
	watchParams.Repositories.Type = xrayServicesUtils.WatchRepositoriesByName
	watchParams.Repositories.Repositories[env.repo] = xrayServicesUtils.WatchRepository{Name: env.repo, BinMgrID: "default", RepoType: xrayServicesUtils.WatchRepositoryLocal}
	watchParams.Policies = []xrayServicesUtils.AssignedPolicy{{Name: policyName, Type: string(xrayServicesUtils.Security)}}
	// Xray accepts a watch on the repository only after it learns that the repository is indexed.
	retryUntil(t, "create the Xray watch", func() error { return xrayManager.CreateWatch(watchParams) })
	t.Cleanup(func() { assert.NoError(t, xrayManager.DeleteWatch(watchName)) })

	// The watch takes effect after a while. Push with the native docker client until the download is blocked.
	probeTag := env.buildImage(t, "probe", "--provenance=false")
	retryUntil(t, "see Xray block the download of a pushed image", func() error {
		if output, err := exec.Command("docker", "push", probeTag).CombinedOutput(); err != nil {
			return fmt.Errorf("docker push: %w: %s", err, output)
		}
		_, err := env.servicesManager.ReadRemoteFile(env.manifestPath(probeTag, container.ManifestJsonFile))
		if container.IsXrayDownloadBlockedError(err) {
			return nil
		}
		// Push new content next time: the content pushed now may be scanned already.
		probeTag = env.buildImage(t, "probe", "--provenance=false")
		return fmt.Errorf("the download wasn't blocked by Xray: %v", err)
	})
	return env
}

func retryUntil(t *testing.T, description string, task func() error) {
	executor := &clientUtils.RetryExecutor{
		MaxRetries:               30,
		RetriesIntervalMilliSecs: 10000,
		LogMsgPrefix:             "[" + description + "]",
		ErrorMessage:             "failed to " + description,
		ExecutionHandler: func() (bool, error) {
			err := task()
			return err != nil, err
		},
	}
	require.NoError(t, executor.Execute())
}

// Build an image with unique content on the vulnerable base image. Xray hasn't scanned it, so right after it's pushed,
// its download is blocked.
func (env *xrayBlockTestEnv) buildImage(t *testing.T, name, provenance string) string {
	imageTag := path.Join(env.registryHost, env.repo, tests.DockerImageName+"-xray-block") + ":" + name
	buildContext := t.TempDir()
	dockerfile := fmt.Sprintf("FROM %s\nRUN echo %d > /unique.txt\n", env.baseImage, time.Now().UnixNano())
	require.NoError(t, os.WriteFile(filepath.Join(buildContext, "Dockerfile"), []byte(dockerfile), 0644)) //#nosec G703 -- test code, path built from a test temp dir
	output, err := exec.Command("docker", "build", provenance, "--tag", imageTag, buildContext).CombinedOutput()
	require.NoError(t, err, string(output))
	t.Cleanup(func() { tests2.DeleteTestImage(t, imageTag, container.DockerClient) })
	return imageTag
}

// Run 'jf docker push' with build-info collection, with or without --skip-build-info-on-xray-block.
func (env *xrayBlockTestEnv) push(imageTag, buildNumber string, skipOnXrayBlock bool) error {
	args := []string{"docker", "push", imageTag, "--build-name=" + env.buildName, "--build-number=" + buildNumber}
	if skipOnXrayBlock {
		args = append(args, "--"+coreContainer.SkipBuildInfoOnXrayBlockFlag)
	}
	return runJfrogCliWithoutAssertion(args...)
}

func (env *xrayBlockTestEnv) manifestPath(imageTag, manifestName string) string {
	imagePath := strings.TrimPrefix(imageTag, env.registryHost+"/")
	return path.Join(strings.Replace(imagePath, ":", "/", 1), manifestName)
}

// The test is meaningful only if Xray blocked the download of the pushed manifest.
func (env *xrayBlockTestEnv) assertManifestBlocked(t *testing.T, imageTag, manifestName string) {
	_, err := env.servicesManager.ReadRemoteFile(env.manifestPath(imageTag, manifestName))
	assert.True(t, container.IsXrayDownloadBlockedError(err), "expected Xray to block the download of %s of %s, got: %v", manifestName, imageTag, err)
}

func (env *xrayBlockTestEnv) publishAndGetModules(t *testing.T, buildNumber string) []entities.Module {
	runRt(t, "build-publish", env.buildName, buildNumber)
	publishedBuildInfo, found, err := tests.GetBuildInfo(serverDetails, env.buildName, buildNumber)
	require.NoError(t, err)
	require.True(t, found, "build info was expected to be found")
	return publishedBuildInfo.BuildInfo.Modules
}

// The module of an image holds manifest.json, the image config, and every distinct layer of the local image, with their
// checksums. It has no dependencies, since the base image layers are told only by the manifest.
// imageId is the config digest from the docker.image.id property, or empty when the module has no such property.
func (env *xrayBlockTestEnv) assertImageArtifacts(t *testing.T, module entities.Module, imageTag, imageId string) {
	output, err := exec.Command("docker", "image", "inspect", "--format", "{{json .RootFS.Layers}}", imageTag).Output()
	require.NoError(t, err)
	distinctLayers := make(map[string]struct{})
	for _, diffId := range strings.Split(strings.Trim(strings.TrimSpace(string(output)), "[]"), ",") {
		distinctLayers[strings.Trim(diffId, `"`)] = struct{}{}
	}
	names := artifactsNames(module)
	require.Len(t, names, 2+len(distinctLayers), "expected manifest.json, the config and the layers, got %v", names)
	assert.Equal(t, container.ManifestJsonFile, names[0])
	if imageId != "" {
		assert.Equal(t, strings.Replace(imageId, ":", "__", 1), names[1])
	}
	for _, name := range names[1:] {
		assert.True(t, strings.HasPrefix(name, "sha256__"), "unexpected artifact %s", name)
	}
	assertArtifactsChecksums(t, module)
	assert.Empty(t, module.Dependencies)
}

func assertArtifactsChecksums(t *testing.T, module entities.Module) {
	for _, artifact := range module.Artifacts {
		assert.NotEmpty(t, artifact.Sha1, "sha1 of %s", artifact.Name)
		assert.NotEmpty(t, artifact.Md5, "md5 of %s", artifact.Name)
		assert.NotEmpty(t, artifact.Sha256, "sha256 of %s", artifact.Name)
	}
}

// The files of the image get the build properties, so promotion copies them.
func (env *xrayBlockTestEnv) assertBuildPropertiesSet(t *testing.T, buildNumber string) {
	searchSpec := spec.NewBuilder().Pattern(env.repo + "/*").Build(env.buildName + "/" + buildNumber).Recursive(true).BuildSpec()
	searchCmd := generic.NewSearchCommand()
	searchCmd.SetServerDetails(serverDetails).SetSpec(searchSpec)
	reader, err := searchCmd.Search()
	require.NoError(t, err)
	defer readerCloseAndAssert(t, reader)
	totalResults, err := reader.Length()
	assert.NoError(t, err)
	assert.Greater(t, totalResults, 2, "expected build properties on the pushed image's files")
}

func artifactsNames(module entities.Module) []string {
	names := make([]string, 0, len(module.Artifacts))
	for _, artifact := range module.Artifacts {
		names = append(names, artifact.Name)
	}
	return names
}

func moduleProperty(t *testing.T, module entities.Module, key string) string {
	properties, ok := module.Properties.(map[string]interface{})
	require.True(t, ok, "unexpected module properties %v", module.Properties)
	value, ok := properties[key].(string)
	require.True(t, ok, "expected the %s property, got %v", key, properties)
	return value
}
