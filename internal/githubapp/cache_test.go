package githubapp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeMints counts the token POSTs the fake has received.
func fakeMints(g *fakeGitHub) int {
	n := 0
	for _, r := range g.requests() {
		if r.Method == "POST" {
			n++
		}
	}
	return n
}

func mustToken(t *testing.T, env *fakeEnv, repo string, perms Permissions) Token {
	t.Helper()
	tok, err := env.client.Token(context.Background(), repo, perms)
	if err != nil {
		t.Fatalf("Token(%q, %+v): %v", repo, perms, err)
	}
	return tok
}

func TestCacheReusesUntilFiveMinutesLeft(t *testing.T) {
	env := newFakeEnv(t)
	first := mustToken(t, env, fakeRepo, fakeReadContents)
	reqs, signs := env.gh.count(), env.signer.count()

	env.clock.Set(first.ExpiresAt.Add(-5*time.Minute - time.Second))
	again := mustToken(t, env, fakeRepo, fakeReadContents)
	if again.Value() != first.Value() {
		t.Errorf("token not reused 1s before the margin: %q != %q", again.Value(), first.Value())
	}
	if env.gh.count() != reqs || env.signer.count() != signs {
		t.Errorf("reuse made %d requests and %d Sign calls", env.gh.count()-reqs, env.signer.count()-signs)
	}

	env.clock.Set(first.ExpiresAt.Add(-5*time.Minute + time.Second))
	fresh := mustToken(t, env, fakeRepo, fakeReadContents)
	if fresh.Value() == first.Value() {
		t.Error("token reused 1s inside the 5 minute margin")
	}
	if env.gh.count() != reqs+2 {
		t.Errorf("re-mint made %d requests, want 2", env.gh.count()-reqs)
	}
	if env.signer.count() == signs {
		t.Error("re-mint made no Sign call")
	}
	if left := fresh.ExpiresAt.Sub(env.clock.Now()); left <= 5*time.Minute {
		t.Errorf("returned token has only %v left", left)
	}
}

func TestCacheMintsAgainAtExactlyFiveMinutesLeft(t *testing.T) {
	env := newFakeEnv(t)
	first := mustToken(t, env, fakeRepo, fakeReadContents)
	env.clock.Set(first.ExpiresAt.Add(-5 * time.Minute))
	second := mustToken(t, env, fakeRepo, fakeReadContents)
	if second.Value() == first.Value() {
		t.Error("token reused with exactly 5 minutes left")
	}
	if got := fakeMints(env.gh); got != 2 {
		t.Errorf("%d mints, want 2", got)
	}
}

func TestCacheSpellingsShareAnEntry(t *testing.T) {
	env := newFakeEnv(t)
	first := mustToken(t, env, "https://github.com/acme/payments", fakeReadContents)
	n := env.gh.count()
	for _, spelling := range []string{
		"https://GitHub.com/Acme/Payments.git/",
		"https://github.com:443/acme/payments.git",
		"https://github.com/ACME/PAYMENTS/",
	} {
		got := mustToken(t, env, spelling, fakeReadContents)
		if got.Value() != first.Value() {
			t.Errorf("%q minted a new token", spelling)
		}
	}
	if env.gh.count() != n {
		t.Errorf("spellings made %d extra requests", env.gh.count()-n)
	}
}

func TestCacheSeparatesPermissionsAndRepositories(t *testing.T) {
	env := newFakeEnv(t)
	a := mustToken(t, env, fakeRepo, fakeReadContents)
	b := mustToken(t, env, fakeRepo, Permissions{Contents: AccessRead, PullRequests: AccessRead})
	c := mustToken(t, env, "https://github.com/acme/other", fakeReadContents)
	if a.Value() == b.Value() || a.Value() == c.Value() || b.Value() == c.Value() {
		t.Errorf("tokens shared across entries: %q %q %q", a.Value(), b.Value(), c.Value())
	}
	if got := mustToken(t, env, fakeRepo, Permissions{Contents: AccessRead, PullRequests: AccessRead}); got.Value() != b.Value() {
		t.Error("same repository and permissions did not hit the cache")
	}
	if got := fakeMints(env.gh); got != 3 {
		t.Errorf("%d mints, want 3", got)
	}
}

func TestShortLivedTokenIsReturnedButNotCached(t *testing.T) {
	for _, life := range []time.Duration{5 * time.Minute, 4 * time.Minute, time.Minute} {
		t.Run(life.String(), func(t *testing.T) {
			env := newFakeEnv(t)
			env.gh.set(func(g *fakeGitHub) { g.expiresIn = life })
			first := mustToken(t, env, fakeRepo, fakeReadContents)
			if first.Value() == "" {
				t.Fatal("short-lived token not returned")
			}
			second := mustToken(t, env, fakeRepo, fakeReadContents)
			if second.Value() == first.Value() {
				t.Error("short-lived token was cached")
			}
			if got := fakeMints(env.gh); got != 2 {
				t.Errorf("%d mints, want 2", got)
			}
		})
	}
}

func TestFailuresAreNotCached(t *testing.T) {
	env := newFakeEnv(t)
	env.gh.set(func(g *fakeGitHub) { g.mint = fakeAnswer{Status: 500, Message: "boom"} })
	if _, err := env.client.Token(context.Background(), fakeRepo, fakeReadContents); err == nil {
		t.Fatal("want error")
	}
	env.gh.set(func(g *fakeGitHub) { g.mint = fakeAnswer{} })
	tok := mustToken(t, env, fakeRepo, fakeReadContents)
	if tok.Value() == "" {
		t.Error("no token after the failure")
	}
	if got := fakeMints(env.gh); got != 2 {
		t.Errorf("%d mint requests, want 2 (failed then succeeded)", got)
	}

	// A not-installed answer is not remembered either.
	env2 := newFakeEnv(t)
	env2.gh.set(func(g *fakeGitHub) { g.lookup = fakeAnswer{Status: 404, Message: "Not Found"} })
	if _, err := env2.client.Token(context.Background(), fakeRepo, fakeReadContents); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("err = %v", err)
	}
	env2.gh.set(func(g *fakeGitHub) { g.lookup = fakeAnswer{} })
	if _, err := env2.client.Token(context.Background(), fakeRepo, fakeReadContents); err != nil {
		t.Errorf("failure was cached: %v", err)
	}
}

func TestRefusedCallsDoNotPoisonCache(t *testing.T) {
	env := newFakeEnv(t)
	if _, err := env.client.Token(context.Background(), fakeRepo, Permissions{}); err == nil {
		t.Fatal("want error")
	}
	mustToken(t, env, fakeRepo, fakeReadContents)
}

func TestConcurrentTokenCalls(t *testing.T) {
	env := newFakeEnv(t)
	repos := []string{fakeRepo, "https://GitHub.com/Acme/Payments.git", "https://github.com/acme/other"}
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := env.client.Token(context.Background(), repos[i%len(repos)], fakeReadContents)
			if err == nil && tok.Value() == "" {
				err = errors.New("empty token value")
			}
			errs <- err
			if i%8 == 0 {
				env.client.Invalidate(repos[i%len(repos)])
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

func TestInvalidate(t *testing.T) {
	env := newFakeEnv(t)
	other := "https://github.com/acme/other"
	both := Permissions{Contents: AccessRead, PullRequests: AccessRead}
	a1 := mustToken(t, env, fakeRepo, fakeReadContents)
	a2 := mustToken(t, env, fakeRepo, both)
	b1 := mustToken(t, env, other, fakeReadContents)
	mints := fakeMints(env.gh)

	env.client.Invalidate("https://GitHub.com/Acme/Payments.git/")

	if got := mustToken(t, env, fakeRepo, fakeReadContents); got.Value() == a1.Value() {
		t.Error("contents-only token survived Invalidate")
	}
	if got := mustToken(t, env, fakeRepo, both); got.Value() == a2.Value() {
		t.Error("contents+PR token survived Invalidate")
	}
	if got := fakeMints(env.gh); got != mints+2 {
		t.Errorf("%d re-mints, want 2", got-mints)
	}
	if got := mustToken(t, env, other, fakeReadContents); got.Value() != b1.Value() {
		t.Error("Invalidate of one repository dropped another's token")
	}
	if got := fakeMints(env.gh); got != mints+2 {
		t.Errorf("other repository was re-minted (%d mints)", got-mints)
	}
}

func TestInvalidateUnparseableIsNoop(t *testing.T) {
	env := newFakeEnv(t)
	first := mustToken(t, env, fakeRepo, fakeReadContents)
	for _, bad := range []string{"", "not a url", "git@github.com:acme/payments.git", "http://github.com/acme/payments", "https://github.com/acme"} {
		env.client.Invalidate(bad)
	}
	if got := mustToken(t, env, fakeRepo, fakeReadContents); got.Value() != first.Value() {
		t.Error("an unparseable Invalidate dropped a cached token")
	}
}

func TestInvalidateWithNothingCached(t *testing.T) {
	env := newFakeEnv(t)
	env.client.Invalidate(fakeRepo)
	mustToken(t, env, fakeRepo, fakeReadContents)
}
