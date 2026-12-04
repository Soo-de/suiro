package githubapp

import "testing"

func TestParseRepoURLAccepts(t *testing.T) {
	tests := []struct {
		in                string
		host, owner, name string
		url               string
	}{
		{"https://github.com/acme/payments", "github.com", "acme", "payments", "https://github.com/acme/payments"},
		{"https://GitHub.com/Acme/Payments.git/", "github.com", "Acme", "Payments", "https://github.com/acme/payments"},
		{"https://github.com/acme/payments.git", "github.com", "acme", "payments", "https://github.com/acme/payments"},
		{"https://github.com/acme/payments/", "github.com", "acme", "payments", "https://github.com/acme/payments"},
		{"https://github.com:443/acme/payments", "github.com", "acme", "payments", "https://github.com/acme/payments"},
		{"https://ghe.example.com:8443/a/b", "ghe.example.com:8443", "a", "b", "https://ghe.example.com:8443/a/b"},
		{"https://github.com/my_org-1/re.po_x-2", "github.com", "my_org-1", "re.po_x-2", "https://github.com/my_org-1/re.po_x-2"},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			r, err := ParseRepoURL(tc.in)
			if err != nil {
				t.Fatalf("ParseRepoURL(%q): %v", tc.in, err)
			}
			if r.Host != tc.host || r.Owner != tc.owner || r.Name != tc.name {
				t.Errorf("got %+v, want host=%q owner=%q name=%q", r, tc.host, tc.owner, tc.name)
			}
			if got := r.URL(); got != tc.url {
				t.Errorf("URL() = %q, want %q", got, tc.url)
			}
		})
	}
}

func TestParseRepoURLSpellingsShareCanonicalURL(t *testing.T) {
	a, err := ParseRepoURL("https://github.com/acme/payments")
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseRepoURL("https://GITHUB.COM:443/ACME/Payments.git/")
	if err != nil {
		t.Fatal(err)
	}
	if a.URL() != b.URL() {
		t.Errorf("%q != %q", a.URL(), b.URL())
	}
}

func TestParseRepoURLRejects(t *testing.T) {
	tests := []string{
		"",
		"http://github.com/acme/payments",
		"ssh://git@github.com/acme/payments.git",
		"git@github.com:acme/payments.git",
		"github.com/acme/payments",
		"https://user@github.com/acme/payments",
		"https://user:pw@github.com/acme/payments",
		"https://github.com/acme/payments?x=1",
		"https://github.com/acme/payments?",
		"https://github.com/acme/payments#frag",
		"https://github.com/acme/payments#",
		"https://github.com/acme",
		"https://github.com/",
		"https://github.com",
		"https://github.com/acme/payments/extra",
		"https://github.com//payments",
		"https://github.com/acme//payments",
		"https://github.com/./payments",
		"https://github.com/acme/.",
		"https://github.com/../payments",
		"https://github.com/acme/..",
		"https://github.com/ac%6De/payments",
		"https://github.com/acme/pay%2Fments",
		"https://github.com/acme/pay ments",
		"https://github.com/acme/pay$ments",
		"https://github.com/acme/pay@ments",
		"https://github.com/acme/pay:ments",
		"https://github.com/acme/.git",
		"https://github.com/acme/.git/",
		"https://github.com/acme/payments\n",
		"https://github.com:0/acme/payments",
		"https://github.com:08443/acme/payments",
		"https://github.com:65536/acme/payments",
		"https://github.com:/acme/payments",
	}
	for _, in := range tests {
		t.Run(in, func(t *testing.T) {
			if r, err := ParseRepoURL(in); err == nil {
				t.Errorf("ParseRepoURL(%q) = %+v, want error", in, r)
			}
		})
	}
}
