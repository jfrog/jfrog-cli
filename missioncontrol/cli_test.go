package missioncontrol

import (
	"bytes"
	"flag"
	"testing"

	coreformat "github.com/jfrog/jfrog-cli-core/v2/common/format"
	"github.com/jfrog/jfrog-cli-core/v2/utils/coreutils"
	coretests "github.com/jfrog/jfrog-cli-core/v2/utils/tests"
	clientlog "github.com/jfrog/jfrog-client-go/utils/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli"
)

// ---- jpd-add tests ----

func TestPrintJpdAddResponse_JSON(t *testing.T) {
	var buf bytes.Buffer
	body := []byte(`{"id":"jpd1","name":"My JPD","url":"https://my.jfrog.io"}`)
	err := printJpdAddResponse(body, coreformat.Json, &buf)
	require.NoError(t, err)
	// JSON goes via log.Output; verify no error and no table output.
	assert.Empty(t, buf.String())
}

func TestPrintJpdAddResponse_Table(t *testing.T) {
	var buf bytes.Buffer
	body := []byte(`{"id":"jpd1","name":"My JPD","url":"https://my.jfrog.io","location":"US","type":"EDGE"}`)
	err := printJpdAddResponse(body, coreformat.Table, &buf)
	require.NoError(t, err)
	output := buf.String()
	assert.Contains(t, output, "FIELD")
	assert.Contains(t, output, "VALUE")
	assert.Contains(t, output, "id")
	assert.Contains(t, output, "jpd1")
	assert.Contains(t, output, "name")
	assert.Contains(t, output, "My JPD")
}

func TestPrintJpdAddResponse_Table_UnknownKeys(t *testing.T) {
	var buf bytes.Buffer
	body := []byte(`{"custom_field":"custom_value","another_field":"another_value"}`)
	err := printJpdAddResponse(body, coreformat.Table, &buf)
	require.NoError(t, err)
	output := buf.String()
	assert.Contains(t, output, "custom_field")
	assert.Contains(t, output, "custom_value")
	assert.Contains(t, output, "another_field")
	assert.Contains(t, output, "another_value")
}

func TestPrintJpdAddResponse_UnsupportedFormat(t *testing.T) {
	err := printJpdAddResponse([]byte(`{}`), coreformat.Sarif, &bytes.Buffer{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}

// ---- license-deploy tests ----

func TestPrintLicenseDeployResponse_JSON(t *testing.T) {
	var buf bytes.Buffer
	body := []byte(`{"bucket_id":"bucket1","jpd_id":"jpd1","license_count":5}`)
	err := printLicenseDeployResponse(body, coreformat.Json, &buf)
	require.NoError(t, err)
	// JSON goes via log.Output; verify no error and no table output.
	assert.Empty(t, buf.String())
}

func TestPrintLicenseDeployResponse_Table(t *testing.T) {
	var buf bytes.Buffer
	body := []byte(`{"bucket_id":"bucket1","jpd_id":"jpd1","license_count":5,"status":"deployed"}`)
	err := printLicenseDeployResponse(body, coreformat.Table, &buf)
	require.NoError(t, err)
	output := buf.String()
	assert.Contains(t, output, "FIELD")
	assert.Contains(t, output, "VALUE")
	assert.Contains(t, output, "bucket_id")
	assert.Contains(t, output, "bucket1")
	assert.Contains(t, output, "jpd_id")
	assert.Contains(t, output, "jpd1")
}

func TestPrintLicenseDeployResponse_Table_UnknownKeys(t *testing.T) {
	var buf bytes.Buffer
	body := []byte(`{"extra_field":"extra_value","another_field":"another_value"}`)
	err := printLicenseDeployResponse(body, coreformat.Table, &buf)
	require.NoError(t, err)
	output := buf.String()
	assert.Contains(t, output, "extra_field")
	assert.Contains(t, output, "extra_value")
	assert.Contains(t, output, "another_field")
	assert.Contains(t, output, "another_value")
}

func TestPrintLicenseDeployResponse_UnsupportedFormat(t *testing.T) {
	err := printLicenseDeployResponse([]byte(`{}`), coreformat.Sarif, &bytes.Buffer{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}

func TestPrintLicenseAcquireResponse_Table(t *testing.T) {
	var buf bytes.Buffer
	err := printLicenseAcquireResponse("ABCD-1234-EFGH-5678", coreformat.Table, &buf)
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "FIELD")
	assert.Contains(t, output, "VALUE")
	assert.Contains(t, output, "license_key")
	assert.Contains(t, output, "ABCD-1234-EFGH-5678")
}

func TestPrintLicenseAcquireResponse_JSON(t *testing.T) {
	var buf bytes.Buffer
	err := printLicenseAcquireResponse("ABCD-1234-EFGH-5678", coreformat.Json, &buf)
	require.NoError(t, err)
	// JSON goes via log.Output; verify no error and no table output.
	assert.Empty(t, buf.String())
}

func TestPrintLicenseAcquireResponse_UnsupportedFormat(t *testing.T) {
	err := printLicenseAcquireResponse("key", coreformat.Sarif, &bytes.Buffer{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}

// Mission Control commands read --password themselves, so they check the password policy themselves.
func TestCreateMissionControlDetailsPasswordPolicy(t *testing.T) {
	cleanUpJfrogHome, err := coretests.SetJfrogHome()
	require.NoError(t, err)
	defer cleanUpJfrogHome()
	// No saved server and no CI: the command would offer to configure one. CI=true skips the offer.
	t.Setenv(coreutils.CI, "true")
	testCases := []struct {
		name        string
		password    string
		policy      string
		expectWarn  bool
		expectError bool
	}{
		{name: "password, warn", password: "password", policy: "warn", expectWarn: true},
		{name: "password, error", password: "password", policy: "error", expectError: true},
		{name: "reference token, error", password: coretests.DummyReferenceToken(), policy: "error"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv(coreutils.PasswordPolicyEnv, testCase.policy)
			serverId := coretests.UniqueServerId("mc")
			set := flag.NewFlagSet("test", 0)
			set.String("url", "https://acme.jfrog.io/mc/", "")
			set.String("user", "admin", "")
			set.String("password", testCase.password, "")
			set.String("server-id", serverId, "")
			_, stderr, previousLog := coretests.RedirectLogOutputToBuffer()
			defer clientlog.SetLogger(previousLog)

			details, err := createMissionControlDetails(cli.NewContext(nil, set, nil))
			if testCase.expectError {
				assert.ErrorContains(t, err, coretests.ExpectedUnsupportedError)
			} else {
				require.NoError(t, err)
				assert.Equal(t, testCase.password, details.Password)
			}
			if testCase.expectWarn {
				assert.Contains(t, stderr.String(), "Server ID '"+serverId+"': "+coretests.ExpectedDeprecationWarning)
			} else {
				assert.NotContains(t, stderr.String(), coretests.ExpectedDeprecationWarning)
			}
		})
	}
}
