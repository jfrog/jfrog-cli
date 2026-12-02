package tokenverify

var Usage = []string{"atv", "atv --token-file=<path>"}

func GetDescription() string {
	return `Verifies a JFrog access token, JWT or reference. A JWT's signature and expiry are checked locally first. The configured JFrog server is then asked whether it accepts the token, and the token's format and type are reported. Its revocability is reported too.`
}

func GetAIDescription() string {
	return `Verify a JFrog Platform access token, JWT or reference, and report its format and what kind of token it is. For a JWT, the signature is checked against the configured server's root certificate and the claims and expiry are validated. The server is then asked with the token through GET /artifactory/api/system/version and, if that doesn't accept it, GET /access/api/v1/tokens/me; the token is valid when either accepts it. A value without dots isn't shaped like a JWT, so it's treated as a possible reference token and checked the same way, tokens/me first, since that call also returns the token's details.

When to use:
- Checking whether a token is still valid before using it in CI.
- Finding out what kind of token you were given: a JWT or a reference token, and its types (identity, admin, groups, roles, entitlements, scoped, internal, Connect or Mission Control pairing).
- Debugging authentication failures caused by an expired, revoked or foreign token.

Prerequisites:
- A server configured with jf config add or jf login. Its credentials are never used to verify the token, and its tokens are never refreshed.

Common patterns:
  $ jf atv                                                 # paste the token at the hidden prompt
  $ jf atc | jf atv                                        # verify a freshly minted token
  $ jf atc --reference | jq -r .reference_token | jf atv   # verify a reference token
  $ jf atv --token-file=token.txt                          # read the token from a file
  $ jf atv --token-file=token.txt --format=json | jq 'select(.valid).types'   # types only when the token is valid
  $ jf atv --token-file=token.txt --format=json | jq -r .status              # valid, invalid or unverified
  $ jf atv --token-file=token.txt --format=json | jq -r .revocability        # Revocable, Non-revocable or Unknown

Gotchas:
- The token can't be passed as an argument, because arguments are visible to other processes and kept in shell history. Use stdin or --token-file.
- Without --token-file, the token is read from stdin. In a terminal, it prompts and waits without echoing the input. The prompt reads a single line: if the pasted text has more lines, it's all discarded, so pass multi-line input such as jf atc's JSON with --token-file or through a pipe. Terminals that can't hide input, such as Git Bash's, need --token-file or a pipe.
- Only configured servers can be used. There's no --insecure-tls: trust a private CA by adding it to ~/.jfrog/security/certs.
- A value without dots isn't shaped like a JWT, so it's treated as a reference token and sent to the server as is. Only the server knows a reference token's details, so a revoked one has no data to show. A value with dots that doesn't parse as a JWT fails locally and is never sent.
- JSON input is read for its access_token value, so to verify the reference token from jf atc --reference output, extract reference_token first.
- The types come from the token's scopes only, one per kind of scope, so a token can have several. Quoted scopes and the legacy member-of-groups: and api:* scopes are recognized.
- A token with a scope starting with internal: has Internal Token among its types. Connect pairing, Connect device and Mission Control pairing scopes are also reported by name.
- A JWT is sent to the server only after its signature checks out. The token is checked with two calls, GET /artifactory/api/system/version and GET /access/api/v1/tokens/me, because each turns away some valid tokens (Artifactory a token whose audience excludes it, tokens/me some scopes). The second call is made only when the first doesn't accept the token. When neither does, the message shows the last call's answer, or the last 401 or 403 when there was one, with the server's error message: the token is revoked for a 401, rejected for a 403, and unverified when neither call could be reached or answered as expected. A value that was never a token is reported as revoked too, since the server answers 401 for it.
- --format=json output has a format field: JWT or Reference. For a reference token, the payload is the token details the server returned.
- --format=json output has a status field: valid, invalid (the token was checked and failed), or unverified (the check couldn't be done: no configured server, the server couldn't be reached, or it answered unexpectedly). The table shows the last case as "Couldn't verify".
- The token's revocability is always reported: Revocable, Non-revocable or Unknown. A non-revocable token can't be revoked and stays valid until it expires. It's decided from the token's expiry, its ext.revocable mark, whether it's refreshable, and the server's revocable expiry threshold, which is read anonymously from GET /access/api/v1/config/shared. It's Unknown when it couldn't be decided: the server rejected the token or couldn't be reached, or something it depends on couldn't be checked, e.g. a reference token's ext field, which the server doesn't return.
- The exit code is 1 when the token is invalid or unverified; check status in the JSON output to tell them apart. The payload, the types its scopes claim and the revocability are printed even then, whenever there's token data to show; the verdict line above the tables says whether the token was verified.

Related: jf atc, jf eot

QA:
Q: How do I check whether a JFrog access token is still valid?
A: Run jf atv and paste the token at the prompt, or use jf atv --token-file=<path>

Q: How do I verify the token that jf atc just created and get JSON output?
A: jf atc | jf atv --format=json
`
}
