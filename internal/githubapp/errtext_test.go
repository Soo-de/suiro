package githubapp_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/githubapp"
)

type errtextSigner struct{}

func (errtextSigner) Sign(context.Context, []byte) ([]byte, error) { return make([]byte, 256), nil }

func TestNewClientBadHostErrorText(t *testing.T) {
	_, err := githubapp.NewClient(githubapp.Config{AppID: "12345", Signer: errtextSigner{}, Host: "bad host"})
	if err == nil {
		t.Fatal("NewClient accepted Host \"bad host\"")
	}
	if !strings.HasPrefix(err.Error(), "githubapp: Config.Host: ") {
		t.Errorf("error %q does not start with %q", err, "githubapp: Config.Host: ")
	}
}

func TestParseRepoURLErrorText(t *testing.T) {
	_, err := githubapp.ParseRepoURL("https://exa*mple.com/a/b")
	if err == nil {
		t.Fatal("ParseRepoURL accepted a bad host")
	}
	if !strings.HasPrefix(err.Error(), "githubapp: repository URL: ") {
		t.Errorf("error %q does not start with %q", err, "githubapp: repository URL: ")
	}
}
