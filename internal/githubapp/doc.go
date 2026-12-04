// Package githubapp authenticates as the organization's GitHub App and hands
// git-collector short-lived installation tokens, each limited to one
// repository and to read-only permissions, cached in memory until shortly
// before they expire.
//
// The app JWT is issued 60 s in the past and lives 10 minutes in total, so a
// clock up to 60 s ahead of GitHub's still works; one further ahead gets the
// JWT rejected. Its digest is signed by a Signer: FileSigner reads the key
// from a mounted file once, and a KMS signer can replace it without changing
// callers.
//
// Limits: a token travels only in the Authorization header to the configured
// API, never in the environment, a command line or a log, and no error or
// formatted Token contains it. A cached token is reused only while more than
// 5 minutes are left; a freshly minted one is returned as GitHub issued it
// and cached only with more than 5 minutes left. The package never logs and
// reads no environment variables itself; the default HTTP client honours the
// standard proxy variables (HTTPS_PROXY, NO_PROXY). Requests go only to the
// configured API; redirects are not followed.
package githubapp
