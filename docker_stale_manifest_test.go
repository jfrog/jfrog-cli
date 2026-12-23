package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"testing"

	"github.com/jfrog/jfrog-cli/inttestutils"
	"github.com/jfrog/jfrog-cli/utils/tests"
	"github.com/jfrog/jfrog-client-go/utils/io/fileutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RTECO-1727: 'build-docker-create' of a pushed manifest list, whose tag folder also holds a manifest.json left by an
// earlier push of the tag, panicked with a nil pointer: the stale manifest was used, and its config layer isn't there.
// Pushing alone doesn't leave both files in the tag folder (Artifactory replaces the file), so the stale manifest is
// copied into the tag folder.
func TestBuildDockerCreateFatManifestWithStaleManifest(t *testing.T) {
	cleanup := initDockerBuildTest(t)
	defer cleanup()

	registryHost := *tests.ContainerRegistry
	if parsedURL, err := url.Parse(registryHost); err == nil && parsedURL.Host != "" {
		registryHost = parsedURL.Host
	}
	imageName := tests.DockerImageName + "-stale-manifest"
	imagePath := path.Join(registryHost, tests.OciLocalRepo, imageName)
	buildName := "stale-manifest" + tests.DockerBuildName
	defer inttestutils.ContainerTestCleanup(t, serverDetails, artHttpDetails, imageName, buildName, tests.OciLocalRepo)

	workspace, err := filepath.Abs(tests.Out)
	require.NoError(t, err)
	require.NoError(t, fileutils.CreateDirIfNotExist(workspace))
	// 'FROM scratch' with a file only: no base image to pull, and no command to run for another platform.
	require.NoError(t, os.WriteFile(filepath.Join(workspace, "content.txt"), []byte("RTECO-1727"), 0644))                                           //#nosec G703 -- test code, path built from test workspace
	require.NoError(t, os.WriteFile(filepath.Join(workspace, "Dockerfile"), []byte("FROM scratch\nARG V\nCOPY content.txt /\nLABEL v=$V\n"), 0644)) //#nosec G703 -- test code, path built from test workspace

	// buildx pushes with the docker credentials, and this test may run before any other test logged docker in.
	require.NoError(t, runJfrogCliWithoutAssertion("docker", "login", *tests.ContainerRegistry))

	// The image: a manifest list. The stale image: a single manifest, pushed to another tag.
	listMetadata := buildxPush(t, workspace, imagePath+":1", "linux/amd64,linux/arm64", "list")
	staleMetadata := buildxPush(t, workspace, imagePath+":stale", "linux/amd64", "stale")
	staleDigest := readBuildxDigest(t, staleMetadata)

	// Leave the stale manifest in the tag folder of the image. A push alone can't create this state: Artifactory replaces
	// the file when a manifest list is pushed over a single-manifest tag, so the stale manifest is copied in.
	runRt(t, "copy", path.Join(tests.OciLocalRepo, imageName, "stale", "manifest.json"), path.Join(tests.OciLocalRepo, imageName, "1")+"/", "--flat")

	t.Run("image is the manifest list", func(t *testing.T) {
		buildNumber := "1"
		runRt(t, "build-docker-create", tests.OciLocalRepo, "--image-file="+listMetadata, "--build-name="+buildName, "--build-number="+buildNumber)
		runRt(t, "build-publish", buildName, buildNumber)

		publishedBuildInfo, found, err := tests.GetBuildInfo(serverDetails, buildName, buildNumber)
		require.NoError(t, err)
		require.True(t, found, "build info was expected to be found")
		var moduleIds []string
		for _, module := range publishedBuildInfo.BuildInfo.Modules {
			moduleIds = append(moduleIds, module.Id)
			assert.NotEmpty(t, module.Artifacts, "module %s has no artifacts", module.Id)
		}
		sort.Strings(moduleIds)
		assert.Equal(t, []string{imageName + ":1", "linux/amd64/" + imageName + ":1", "linux/arm64/" + imageName + ":1"}, moduleIds)
	})

	t.Run("image is the stale manifest", func(t *testing.T) {
		imageFile := filepath.Join(workspace, "stale-image-file")
		require.NoError(t, os.WriteFile(imageFile, []byte(imagePath+":1@"+staleDigest), 0644)) //#nosec G703 -- test code, path built from test workspace
		err := artifactoryCli.Exec("build-docker-create", tests.OciLocalRepo, "--image-file="+imageFile, "--build-name="+buildName, "--build-number=2")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "couldn't find the config layer")
	})
}

// Builds and pushes the image with native buildx, and returns the path of its metadata file.
func buildxPush(t *testing.T, workspace, tag, platforms, label string) string {
	metadataFile := filepath.Join(workspace, "metadata-"+label+".json")
	cmd := exec.Command("docker", "buildx", "build", "--platform", platforms, "--provenance=false", "--build-arg", "V="+label, //#nosec G204 -- test code
		"-t", tag, "--metadata-file", metadataFile, "--push", workspace)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "docker buildx build failed: %s", string(output))
	return metadataFile
}

func readBuildxDigest(t *testing.T, metadataFile string) string {
	content, err := os.ReadFile(metadataFile) //#nosec G304 -- test code, path built from test workspace
	require.NoError(t, err)
	var metadata struct {
		Digest string `json:"containerimage.digest"`
	}
	require.NoError(t, json.Unmarshal(content, &metadata))
	require.NotEmpty(t, metadata.Digest, fmt.Sprintf("no digest in %s", metadataFile))
	return metadata.Digest
}
