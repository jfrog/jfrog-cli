package common

import (
	"strings"

	"github.com/jfrog/jfrog-client-go/artifactory/services"

	"github.com/jfrog/jfrog-cli-core/v2/utils/coreutils"
)

const (
	JfrogCliLogLevel = `	JFROG_CLI_LOG_LEVEL
		[Default: INFO]
		This variable determines the log level of the JFrog CLI.
		Possible values are: DEBUG, INFO, WARN and ERROR.
		If set to ERROR, JFrog CLI logs error messages only.
		It is useful when you wish to read or parse the JFrog CLI output and do not want any other information logged.`

	JfrogCliLogTimestamp = `	JFROG_CLI_LOG_TIMESTAMP
		[Default: TIME]
		Controls the log messages timestamp format.
		Possible values are: TIME, DATE_AND_TIME, and OFF.`

	JfrogCliHomeDir = `	JFROG_CLI_HOME_DIR
		[Default: ~/.jfrog]
		Defines the JFrog CLI home directory path.`

	JfrogCliTempDir = `	JFROG_CLI_TEMP_DIR
		[Default: The operating system's temp directory]
		Defines the temp directory used by JFrog CLI.`

	JfrogCliBuildName = `	JFROG_CLI_BUILD_NAME
		Build name to be used by commands which expect a build name, unless sent as a command argument or option.`

	JfrogCliBuildNumber = `	JFROG_CLI_BUILD_NUMBER
		Build number to be used by commands which expect a build number, unless sent as a command argument or option.`

	JfrogCliBuildProject = `	JFROG_CLI_BUILD_PROJECT
		Artifactory project key.`

	JfrogCliServerID = `	JFROG_CLI_SERVER_ID
		Server ID configured using the config command.`

	JfrogCliUrl = `	JFROG_CLI_URL
		[Default: None]
		JFrog platform URL, used unless the --url command option is sent.`

	//#nosec G101
	JfrogCliAccessToken = `	JFROG_CLI_ACCESS_TOKEN
		[Default: None]
		JFrog access token, used unless the --access-token command option is sent.`

	JfrogCliUser = `	JFROG_CLI_USER
		[Default: None]
		JFrog username, used unless the --user command option is sent.`

	//#nosec G101
	JfrogCliPassword = `	JFROG_CLI_PASSWORD
		[Default: None]
		JFrog password, used unless the --password command option is sent.`

	Ci = `	CI
		[Default: false]
		If true, disables interactive prompts and progress bar.`

	JfrogCliPluginsServer = `	JFROG_CLI_PLUGINS_SERVER
		[Default: Official JFrog CLI Plugins registry]
		Configured Artifactory server ID from which to download JFrog CLI Plugins.`

	JfrogCliPluginsRepo = `	JFROG_CLI_PLUGINS_REPO
		[Default: 'jfrog-cli-plugins']
		Can be optionally used with the JFROG_CLI_PLUGINS_SERVER environment variable.
		Determines the name of the local repository to use.`

	JfrogCliTransitiveDownload = `	JFROG_CLI_TRANSITIVE_DOWNLOAD
		[Default: false]
		Set this option to true to include remote repositories in artifact searches when using the 'rt download' command. 
		The search will target the first five remote repositories within the virtual repository. 
		This feature is available starting from Artifactory version 7.17.0.
		NOTE: Enabling this option may increase the load on Artifactory instances that are proxied by multiple remote repositories. `

	JfrogCliReleasesRepo = `	JFROG_CLI_RELEASES_REPO
		Configured Artifactory repository name from which to download the jar needed by the mvn/gradle command.
		This environment variable's value format should be <server ID configured by the 'jf c add' command>/<repo name>.

		The repository should proxy https://releases.jfrog.io.
		This environment variable is used by the 'jf mvn' and 'jf gradle' commands, and also by the 'jf audit' command, when used for maven or gradle projects.`

	JfrogCliDependenciesDir = `	JFROG_CLI_DEPENDENCIES_DIR
		[Default: $JFROG_CLI_HOME_DIR/dependencies]
		Defines the directory to which JFrog CLI's internal dependencies are downloaded.
		Support by the following commands: maven and gradle`

	JfrogCliMinChecksumDeploySizeKb = `	JFROG_CLI_MIN_CHECKSUM_DEPLOY_SIZE_KB
		[Default: 10]
		Minimum file size in KB for which JFrog CLI performs checksum deploy optimization.
		Supported by the upload command`

	JfrogCliFailNoOp = `	JFROG_CLI_FAIL_NO_OP
		[Default: false]
		Set to true to return exit code 2 if no files are affected.
		Support by the following commands: copy, delete, delete-props, set-props, download, move, search and upload`

	JfrogCliUploadEmptyArchive = `	` + services.JfrogCliUploadEmptyArchiveEnv + `
		[Default: false]
		Set to true to upload an empty archive when '--archive' is set but all files were excluded by exclusion patterns.
		Supported by the upload command`

	JfrogCliEncryptionKey = `   	JFROG_CLI_ENCRYPTION_KEY
		If provided, encrypt the sensitive data stored in the config with the provided key. Must be exactly 32 characters.`

	JfrogCliAvoidNewVersionWarning = `   	JFROG_CLI_AVOID_NEW_VERSION_WARNING
		[Default: false]
		Set to true to skip checking for the latest JFrog CLI version. `

	JfrogCliCommandSummaryOutputDirectory = `    JFROG_CLI_COMMAND_SUMMARY_OUTPUT_DIR
		Defines the directory path where the command summaries data is stored.
		Every command will have its own individual directory within this base directory.`

	JfrogSecurityCliAnalyzerManagerVersion = `    JFROG_CLI_ANALYZER_MANAGER_VERSION
		Specifies the version of Analyzer Manager to be used for security commands, provided in semantic versioning (e.g 1.13.4) format. 
		By default, the latest stable version is used. `

	//#nosec G101
	JfrogCliGithubToken = `    JFROG_CLI_GITHUB_TOKEN
		[Default: None]
		Specifies the GitHub token to be used for cli version check on Github repository.`

	//#nosec G101 -- help text for an environment variable, not a credential.
	JfrogCliPasswordPolicy = `    JFROG_CLI_PASSWORD_POLICY
		[Default: warn]
		What happens when --password, or the password saved in a server configuration, holds a password or API key
		instead of a reference token.
		Possible values are: warn (log a deprecation warning and continue) and error (fail the command).
		Commands that use a saved server with such a password follow this policy. 'config show', 'config export' and
		'config use' only warn, and 'config edit' and 'config remove' do not check, so the server can be fixed.
		It does not apply to interactive 'config add' and 'config edit', which always fail on a password or API key.`

	JfrogCliHideSurvey = `    JFROG_CLI_HIDE_SURVEY
		[Default: false]
		Set to true to hide the survey link that appears after successful command execution.
		The survey is also automatically hidden when JFrog CLI is invoked by a detected AI agent.`
)

var (
	JfrogCliBuildUrl = `	JFROG_CLI_BUILD_URL
		Sets the CI server build URL in the build-info.
		The "` + coreutils.GetCliExecutableName() + ` rt build-publish" command uses the value of this environment variable,
		unless the --build-url command option is sent.`

	JfrogCliEnvExclude = `	JFROG_CLI_ENV_EXCLUDE
		[Default: *password*;*psw*;*secret*;*key*;*token*;*auth*]
		List of case insensitive semicolon-separated(;) patterns in the form of "value1;value2;...".
		Environment variables match those patterns will be excluded.
		This environment variable is used by the "` + coreutils.GetCliExecutableName() + ` rt build-publish" command,
		in case the --env-exclude command option is not sent.`
)

func GetGlobalEnvVars() string {
	return CreateEnvVars(
		JfrogCliLogLevel,
		JfrogCliLogTimestamp,
		JfrogCliHomeDir,
		JfrogCliTempDir,
		JfrogCliBuildName,
		JfrogCliBuildNumber,
		JfrogCliBuildProject,
		JfrogCliServerID,
		JfrogCliUrl,
		JfrogCliAccessToken,
		JfrogCliUser,
		JfrogCliPassword,
		Ci,
		JfrogCliPluginsServer,
		JfrogCliPluginsRepo,
		JfrogCliTransitiveDownload,
		JfrogCliReleasesRepo,
		JfrogCliDependenciesDir,
		JfrogCliMinChecksumDeploySizeKb,
		JfrogCliUploadEmptyArchive,
		JfrogCliBuildUrl,
		JfrogCliEnvExclude,
		JfrogCliFailNoOp,
		JfrogCliEncryptionKey,
		JfrogCliAvoidNewVersionWarning,
		JfrogCliCommandSummaryOutputDirectory,
		JfrogSecurityCliAnalyzerManagerVersion,
		JfrogCliGithubToken,
		JfrogCliPasswordPolicy,
		JfrogCliHideSurvey)
}

func CreateEnvVars(envVars ...string) string {
	var s []string
	s = append(s, envVars...)
	return strings.Join(s, "\n\n")
}
