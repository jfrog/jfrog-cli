package add

var Usage = []string{"config add",
	"config add <server ID>"}

func GetDescription() string {
	return `Adds a server configuration.`
}

func GetAIDescription() string {
	return `Add a named JFrog Platform server configuration to the local config store under ~/.jfrog/. Use this once per platform deployment before running commands that need credentials. The server ID is a stable label you reference later via --server-id or as the active default.

When to use:
- First-time setup on a new machine or CI runner before running any jf command that targets the platform.
- Registering an additional environment (for example a staging server alongside production).

Prerequisites:
- A JFrog Platform URL (the platform base URL, not the Artifactory subpath).
- One of: access token, username and reference token, or interactive prompts. Use a reference token in --password. A password or API key fails in interactive mode; with --interactive=false it logs a deprecation warning and is saved, unless JFROG_CLI_PASSWORD_POLICY=error.
- Write access to ~/.jfrog/ on the local machine.

Common patterns:
  $ jf c add my-server --url=https://mycorp.jfrog.io --user=admin --password=cmVmdGtu... --interactive=false
  $ jf c add my-server --url=https://mycorp.jfrog.io --access-token=eyJ... --interactive=false
  $ jf c add my-server --overwrite
  $ jf c add my-server --legacy

Gotchas:
- The command is interactive by default. Pass --interactive=false in scripts and CI.
- The interactive menu offers 'Username and Password / Reference token'. The password there must be a reference token.
- In interactive mode (the default unless $CI is true), a password or API key in the password field fails the command and nothing is saved.
- With --interactive=false (the default when $CI is true), a password or API key logs a deprecation warning and the server is saved. Set JFROG_CLI_PASSWORD_POLICY=error to fail instead.
- Re-adding an existing server ID fails unless --overwrite is set; use 'jf c edit' to modify in place.
- Server IDs cannot be "delete", "use", "show", or "clear" (reserved names).
- --basic-auth-only is incompatible with --access-token.
- By default the interactive flow only asks for the platform URL. --legacy restores prompts for each service's own URL (Artifactory, Distribution, Xray, Mission Control, Pipelines), for Artifactory v6.x self-hosted setups where these don't share a single platform URL.

Related: jf c edit, jf c show, jf c use, jf login

QA:
Q: What's the JFrog CLI command to configure a new JFrog Platform server?
A: jf c add

Q: I want to add a new server configuration with the URL 'https://my-jfrog-platform.com' and the username 'my-username'. What's the command for that?
A: jf c add --url=https://my-jfrog-platform.com --user=my-username

Q: What's the command to add a new server configuration with the URL 'https://my-jfrog-platform.com' the username 'my-username' and the reference token 'my-reference-token'?
A: jf c add --url='https://my-jfrog-platform.com' --user=my-username --password='my-reference-token'

Q: Can I add a server interactively with a username and a reference token?
A: Yes. Run jf c add, choose 'Username and Password / Reference token', and enter the reference token as the password. A password or API key fails the command in interactive mode.
`
}
