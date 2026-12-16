package config

import (
	"bytes"
	"testing"

	coreformat "github.com/jfrog/jfrog-cli-core/v2/common/format"
	coreconfig "github.com/jfrog/jfrog-cli-core/v2/utils/config"
	"github.com/jfrog/jfrog-cli-core/v2/utils/coreutils"
	coretests "github.com/jfrog/jfrog-cli-core/v2/utils/tests"
	clientlog "github.com/jfrog/jfrog-client-go/utils/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// printConfigShowTable
// ---------------------------------------------------------------------------

func TestPrintConfigShowTable_Basic(t *testing.T) {
	configs := []*coreconfig.ServerDetails{
		{ServerId: "my-server", ArtifactoryUrl: "https://acme.jfrog.io/artifactory"},
	}
	var buf bytes.Buffer
	err := printConfigShowTable(configs, &buf)
	require.NoError(t, err)
	out := buf.String()
	assert.Contains(t, out, "FIELD")
	assert.Contains(t, out, "VALUE")
	assert.Contains(t, out, "server_id")
	assert.Contains(t, out, "my-server")
	assert.Contains(t, out, "artifactory_url")
	assert.Contains(t, out, "https://acme.jfrog.io/artifactory")
}

func TestPrintConfigShowTable_MasksSensitiveFields(t *testing.T) {
	configs := []*coreconfig.ServerDetails{ // #nosec G101
		{ // #nosec G101
			ServerId:                "masked",
			Password:                "secret-password",
			AccessToken:             "secret-token",
			RefreshToken:            "secret-refresh",
			SshPassphrase:           "secret-passphrase",
			ArtifactoryRefreshToken: "secret-art-refresh",
		},
	}
	var buf bytes.Buffer
	err := printConfigShowTable(configs, &buf)
	require.NoError(t, err)
	out := buf.String()
	assert.Contains(t, out, "***")
	assert.NotContains(t, out, "secret-password")
	assert.NotContains(t, out, "secret-token")
	assert.NotContains(t, out, "secret-refresh")
	assert.NotContains(t, out, "secret-passphrase")
}

func TestPrintConfigShowTable_OmitsEmptyFields(t *testing.T) {
	configs := []*coreconfig.ServerDetails{
		{ServerId: "only-id"},
	}
	var buf bytes.Buffer
	err := printConfigShowTable(configs, &buf)
	require.NoError(t, err)
	out := buf.String()
	// Fields that are not set should not appear.
	assert.NotContains(t, out, "artifactory_url")
	assert.NotContains(t, out, "xray_url")
	assert.NotContains(t, out, "user")
	assert.NotContains(t, out, "password")
	assert.NotContains(t, out, "access_token")
	assert.Contains(t, out, "only-id")
}

func TestPrintConfigShowTable_MultipleConfigs(t *testing.T) {
	configs := []*coreconfig.ServerDetails{
		{ServerId: "server-one"},
		{ServerId: "server-two"},
	}
	var buf bytes.Buffer
	err := printConfigShowTable(configs, &buf)
	require.NoError(t, err)
	out := buf.String()
	assert.Contains(t, out, "---")
	assert.Contains(t, out, "server-one")
	assert.Contains(t, out, "server-two")
}

// ---------------------------------------------------------------------------
// printConfigShowJSON
// ---------------------------------------------------------------------------

func TestPrintConfigShowJSON_NoError(t *testing.T) {
	configs := []*coreconfig.ServerDetails{
		{ServerId: "json-server", ArtifactoryUrl: "https://acme.jfrog.io/artifactory"},
		{ServerId: "json-server-2"},
	}
	// JSON is written to log.Output, not to w — just verify no error is returned.
	err := printConfigShowJSON(configs)
	assert.NoError(t, err)
}

// ---------------------------------------------------------------------------
// printConfigShowResponse
// ---------------------------------------------------------------------------

func TestPrintConfigShowResponse_UnsupportedFormat(t *testing.T) {
	configs := []*coreconfig.ServerDetails{{ServerId: "test"}}
	var buf bytes.Buffer
	err := printConfigShowResponse(configs, coreformat.Sarif, &buf)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}

// ---------------------------------------------------------------------------
// sanitizeServerDetails
// ---------------------------------------------------------------------------

func TestSanitizeServerDetails(t *testing.T) {
	original := &coreconfig.ServerDetails{
		ServerId:                "my-server",
		Password:                "real-password",
		SshPassphrase:           "real-passphrase",
		AccessToken:             "real-access-token",
		RefreshToken:            "real-refresh-token",
		ArtifactoryRefreshToken: "real-art-refresh-token",
		User:                    "admin",
	}
	sanitized := sanitizeServerDetails(original)

	// Sensitive fields must be masked.
	assert.Equal(t, "***", sanitized.Password)
	assert.Equal(t, "***", sanitized.SshPassphrase)
	assert.Equal(t, "***", sanitized.AccessToken)
	assert.Equal(t, "***", sanitized.RefreshToken)
	assert.Equal(t, "***", sanitized.ArtifactoryRefreshToken)

	// Non-sensitive fields must be preserved.
	assert.Equal(t, "my-server", sanitized.ServerId)
	assert.Equal(t, "admin", sanitized.User)

	// Original must be unchanged.
	assert.Equal(t, "real-password", original.Password)
	assert.Equal(t, "real-access-token", original.AccessToken)
}

func TestPrintConfigShowResponse_WarnsWhenPasswordIsNotReferenceToken(t *testing.T) {
	referenceToken := coretests.DummyReferenceToken()
	testCases := []struct {
		name       string
		server     *coreconfig.ServerDetails
		format     coreformat.OutputFormat
		expectWarn bool
	}{
		{name: "table, password server", server: &coreconfig.ServerDetails{ServerId: "password-table", User: "admin", Password: "password"}, format: coreformat.Table, expectWarn: true},
		{name: "json, password server", server: &coreconfig.ServerDetails{ServerId: "password-json", User: "admin", Password: "password"}, format: coreformat.Json, expectWarn: true},
		{name: "table, reference token server", server: &coreconfig.ServerDetails{ServerId: "reference-token-table", User: "admin", Password: referenceToken}, format: coreformat.Table},
		{name: "json, access token server", server: &coreconfig.ServerDetails{ServerId: "access-token-json", User: "admin", AccessToken: "token"}, format: coreformat.Json},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.server.Url = "https://acme.jfrog.io/"
			// The warning is logged once per server ID in a process, so each run needs new IDs (go test -count=2).
			testCase.server.ServerId = coretests.UniqueServerId(testCase.server.ServerId)
			stdout, stderr, previousLog := coretests.RedirectLogOutputToBuffer()
			defer clientlog.SetLogger(previousLog)

			var buf bytes.Buffer
			require.NoError(t, printConfigShowResponse([]*coreconfig.ServerDetails{testCase.server}, testCase.format, &buf))

			// The warning goes to the log (stderr), never into the rendered output, so JSON stays parseable.
			assert.NotContains(t, buf.String()+stdout.String(), coretests.ExpectedDeprecationWarning)
			if testCase.expectWarn {
				assert.Contains(t, stderr.String(), coretests.ExpectedDeprecationWarning)
				assert.Contains(t, stderr.String(), "Server ID '"+testCase.server.ServerId+"'")
			} else {
				assert.NotContains(t, stderr.String(), coretests.ExpectedDeprecationWarning)
			}
		})
	}
}

// Editing a server must work whatever the password policy says, so users can fix a server saved with a password.
func TestValidateServerExistenceSkipsPasswordPolicy(t *testing.T) {
	cleanUpJfrogHome, err := coretests.SetJfrogHome()
	require.NoError(t, err)
	defer cleanUpJfrogHome()
	serverId := coretests.UniqueServerId("password-server")
	require.NoError(t, coreconfig.SaveServersConf([]*coreconfig.ServerDetails{
		{ServerId: serverId, Url: "https://acme.jfrog.io/", User: "admin", Password: "password"},
	}))
	for _, policy := range []string{"warn", "error"} {
		t.Run(policy, func(t *testing.T) {
			t.Setenv(coreutils.PasswordPolicyEnv, policy)
			_, stderr, previousLog := coretests.RedirectLogOutputToBuffer()
			defer clientlog.SetLogger(previousLog)

			assert.NoError(t, validateServerExistence(serverId, editOperation))
			assert.ErrorContains(t, validateServerExistence(serverId, addOperation), "already exists")
			assert.NotContains(t, stderr.String(), "(saved config)")
		})
	}
}
