package githubapp

// Repo is a parsed repository URL.
type Repo struct {
	Host  string // lowercase, port kept unless 443
	Owner string // as written
	Name  string // as written, without ".git"
}

// ParseRepoURL parses an https repository URL; see Repo.URL for the
// canonical form.
func ParseRepoURL(s string) (Repo, error) { return Repo{}, errNotImplemented }

// URL returns the canonical form, the cache key and Token.Repository.
func (r Repo) URL() string { return "" }
