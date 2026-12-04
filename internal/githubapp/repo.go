package githubapp

import (
	"fmt"
	"strconv"
	"strings"
)

// Repo is a parsed repository URL.
type Repo struct {
	Host  string // lowercase, port kept unless 443
	Owner string // as written
	Name  string // as written, without ".git"
}

// ParseRepoURL parses an https repository URL of the form
// https://host/owner/name, with an optional ".git" suffix and trailing "/".
// It rejects every other shape instead of guessing.
func ParseRepoURL(s string) (Repo, error) {
	const scheme = "https://"
	if len(s) < len(scheme) || !strings.EqualFold(s[:len(scheme)], scheme) {
		return Repo{}, fmt.Errorf("githubapp: repository URL must start with https://")
	}
	rest := s[len(scheme):]
	if strings.ContainsAny(rest, "?#@%\\ ") {
		return Repo{}, fmt.Errorf("githubapp: repository URL must not hold user info, query, fragment or escapes")
	}
	rest = strings.TrimSuffix(rest, "/")
	parts := strings.Split(rest, "/")
	if len(parts) != 3 {
		return Repo{}, fmt.Errorf("githubapp: repository URL must be https://host/owner/name")
	}
	host, err := parseHost(parts[0])
	if err != nil {
		return Repo{}, err
	}
	owner := parts[1]
	name := strings.TrimSuffix(parts[2], ".git")
	if err := checkSegment(owner); err != nil {
		return Repo{}, err
	}
	if err := checkSegment(name); err != nil {
		return Repo{}, err
	}
	return Repo{Host: host, Owner: owner, Name: name}, nil
}

// parseHost lowercases host[:port] and drops port 443.
func parseHost(h string) (string, error) {
	name, port, hasPort := strings.Cut(h, ":")
	if name == "" {
		return "", fmt.Errorf("githubapp: repository URL has no host")
	}
	for _, r := range name {
		if !isAlnum(r) && r != '.' && r != '-' {
			return "", fmt.Errorf("githubapp: repository URL has an invalid host")
		}
	}
	name = strings.ToLower(name)
	if !hasPort {
		return name, nil
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return "", fmt.Errorf("githubapp: repository URL has an invalid port")
	}
	if n == 443 {
		return name, nil
	}
	return name + ":" + port, nil
}

func checkSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." {
		return fmt.Errorf("githubapp: repository URL has an empty, . or .. path segment")
	}
	for _, r := range seg {
		if !isAlnum(r) && r != '.' && r != '_' && r != '-' {
			return fmt.Errorf("githubapp: repository URL path has an invalid character %q", r)
		}
	}
	return nil
}

func isAlnum(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

// URL returns the canonical form, the cache key and Token.Repository:
// https://host/owner/name with owner and name lowercased.
func (r Repo) URL() string {
	return "https://" + r.Host + "/" + strings.ToLower(r.Owner) + "/" + strings.ToLower(r.Name)
}
