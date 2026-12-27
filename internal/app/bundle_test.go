package app

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// wantRejected checks that the file is refused and that one "suiro:" line, or
// the lines with it, name the cause: every string of all, and one of any when
// any is not empty, ignoring case.
func wantRejected(t *testing.T, data []byte, all, anyOf []string) {
	t.Helper()
	file := testWriteFile(t, data)
	for _, format := range []string{"table", "json"} {
		r := testRunCLI(t, "analyze", "--bundle", file, "--format", format)
		wantNoResult(t, r)
		// The temporary file's path holds the test's name, so it is no cause.
		stderr := strings.ToLower(strings.ReplaceAll(r.stderr, file, "<file>"))
		for _, s := range all {
			if !strings.Contains(stderr, strings.ToLower(s)) {
				t.Errorf("%s: stderr %q does not name %q", format, r.stderr, s)
			}
		}
		if len(anyOf) > 0 && !slices.ContainsFunc(anyOf, func(s string) bool {
			return strings.Contains(stderr, strings.ToLower(s))
		}) {
			t.Errorf("%s: stderr %q names none of %q", format, r.stderr, anyOf)
		}
	}
}

// wantAnalyzed runs the bundle and checks its exit code.
func wantAnalyzed(t *testing.T, data []byte, code int) {
	t.Helper()
	r := testRunCLI(t, "analyze", "--bundle", testWriteFile(t, data), "--format", "json")
	if r.code != code || r.stdout == "" {
		t.Errorf("exit %d, want %d; stdout %d bytes, stderr %q", r.code, code, len(r.stdout), r.stderr)
	}
}

func testDigestOf(t *testing.T, s model.Snapshot) model.Digest {
	t.Helper()
	d, err := model.ComputeDigest(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func testProblem(reason model.ReasonCode, subject string) model.Problem {
	return model.Problem{Reason: reason, Subject: subject}
}

var testPullRequest = model.PullRequest{
	RepoURL: "https://github.com/example/api", Number: 1,
	HeadSHA: "1111111111111111111111111111111111111111", MergeSHA: "2222222222222222222222222222222222222222",
	TargetBranch: "main",
}

func TestValidBundlesAreAnalyzed(t *testing.T) {
	cases := map[string]func(b *model.Bundle){
		"baseline": func(*model.Bundle) {},
		"pull request": func(b *model.Bundle) {
			pr := testPullRequest
			b.Kind, b.PullRequest = model.AnalysisPullRequest, &pr
		},
		"problems in order": func(b *model.Bundle) {
			b.Problems = []model.Problem{
				testProblem(model.ReasonClusterReadStale, "payments/api"),
				testProblem(model.ReasonSourceStale, "payments/api"),
				testProblem(model.ReasonSourceStale, "shop/front"),
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			b := testValidBundle(t)
			change(&b)
			wantAnalyzed(t, testMarshal(t, b), ExitOK)
		})
	}
	t.Run("trailing white space", func(t *testing.T) {
		wantAnalyzed(t, append(testMarshal(t, testValidBundle(t)), " \n\t\n"...), ExitOK)
	})
}

func TestNotOneJSONBundle(t *testing.T) {
	valid := testMarshal(t, testValidBundle(t))
	cases := map[string][]byte{
		"empty file":            {},
		"not JSON":              []byte("kind: baseline\n"),
		"truncated":             valid[:len(valid)/2],
		"last brace missing":    valid[:len(valid)-1],
		"second object":         slices.Concat(valid, []byte("\n{}")),
		"second bundle":         slices.Concat(valid, valid),
		"second scalar":         slices.Concat(valid, []byte(" 1")),
		"trailing text":         slices.Concat(valid, []byte(" tail")),
		"trailing brace":        slices.Concat(valid, []byte("}")),
		"array of one bundle":   slices.Concat([]byte("["), valid, []byte("]")),
		"null":                  []byte("null"),
		"a string, not a value": []byte(`"bundle"`),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			wantRejected(t, data, nil, nil)
		})
	}
}

func TestUnknownFields(t *testing.T) {
	first := func(v any) map[string]any { return v.([]any)[0].(map[string]any) }
	cases := []struct {
		field string
		in    func(root map[string]any) map[string]any
	}{
		{"profle", func(r map[string]any) map[string]any { return r }},
		{"sourceExtra", func(r map[string]any) map[string]any { return first(r["sources"]) }},
		{"gitExtra", func(r map[string]any) map[string]any { return first(r["sources"])["git"].(map[string]any) }},
		{"snapshotExtra", func(r map[string]any) map[string]any { return first(r["snapshots"]) }},
		{"keyExtra", func(r map[string]any) map[string]any { return first(r["snapshots"])["key"].(map[string]any) }},
		{"objectExtra", func(r map[string]any) map[string]any { return first(first(r["snapshots"])["objects"]) }},
		{"profileExtra", func(r map[string]any) map[string]any { return r["profile"].(map[string]any) }},
		{"rulesExtra", func(r map[string]any) map[string]any { return r["rules"].(map[string]any) }},
	}
	for _, c := range cases {
		t.Run(c.field, func(t *testing.T) {
			var root map[string]any
			if err := json.Unmarshal(testMarshal(t, testValidBundle(t)), &root); err != nil {
				t.Fatal(err)
			}
			c.in(root)[c.field] = "x"
			wantRejected(t, testMarshal(t, root), []string{c.field}, nil)
		})
	}
	t.Run("an analysis given as a bundle", func(t *testing.T) {
		a := model.Analysis{
			Kind: model.AnalysisBaseline, Environment: "lab", Status: model.AnalysisDone,
			SchemaVersion: model.SchemaVersion, AlgorithmVersion: model.AlgorithmVersion,
		}
		wantRejected(t, testMarshal(t, testutil.Listed{Analysis: a}), nil, []string{"unknown field", "status"})
	})
}

func TestInvalidBundles(t *testing.T) {
	pr := testPullRequest
	cases := []struct {
		name   string
		change func(t *testing.T, b *model.Bundle)
		// all and anyOf name the cause, see wantRejected.
		all, anyOf []string
	}{
		{"kind empty", func(_ *testing.T, b *model.Bundle) { b.Kind = "" }, []string{"kind"}, nil},
		{"kind unknown", func(_ *testing.T, b *model.Bundle) { b.Kind = "preview" }, []string{"kind"}, nil},
		{"pr without pullRequest", func(_ *testing.T, b *model.Bundle) { b.Kind = model.AnalysisPullRequest },
			nil, []string{"pullRequest", "pull request"}},
		{"baseline with pullRequest", func(_ *testing.T, b *model.Bundle) { b.PullRequest = &pr },
			nil, []string{"pullRequest", "pull request"}},
		{"no sources", func(_ *testing.T, b *model.Bundle) {
			b.Sources, b.Snapshots, b.UsedNamespaces = []model.Source{}, []model.Snapshot{}, nil
		}, []string{"source"}, nil},
		{"sources out of order", func(_ *testing.T, b *model.Bundle) {
			b.Sources[0], b.Sources[1] = b.Sources[1], b.Sources[0]
		}, []string{"source"}, nil},
		{"source repeated", func(_ *testing.T, b *model.Bundle) {
			b.Sources = []model.Source{b.Sources[0], b.Sources[0], b.Sources[1]}
		}, []string{"source"}, nil},
		{"snapshots out of order", func(_ *testing.T, b *model.Bundle) {
			b.Snapshots[0], b.Snapshots[1] = b.Snapshots[1], b.Snapshots[0]
		}, []string{"snapshot"}, nil},
		{"snapshot key repeated", func(_ *testing.T, b *model.Bundle) {
			b.Snapshots = []model.Snapshot{b.Snapshots[0], b.Snapshots[0], b.Snapshots[1]}
		}, nil, []string{"snapshot", "payments/api"}},
		{"problems out of order by reason", func(_ *testing.T, b *model.Bundle) {
			b.Problems = []model.Problem{
				testProblem(model.ReasonSourceStale, "payments/api"),
				testProblem(model.ReasonClusterReadStale, "shop/front"),
			}
		}, []string{"problem"}, nil},
		{"problems out of order by subject", func(_ *testing.T, b *model.Bundle) {
			b.Problems = []model.Problem{
				testProblem(model.ReasonSourceStale, "shop/front"),
				testProblem(model.ReasonSourceStale, "payments/api"),
			}
		}, []string{"problem"}, nil},
		{"objects out of order", func(_ *testing.T, b *model.Bundle) {
			o := b.Snapshots[0].Objects
			o[0], o[1] = o[1], o[0]
		}, nil, []string{"object"}},
		{"object key repeated", func(t *testing.T, b *model.Bundle) {
			s := &b.Snapshots[0]
			s.Objects = []model.Object{s.Objects[0], s.Objects[0], s.Objects[1]}
			s.Digest = testDigestOf(t, *s)
		}, nil, []string{"object"}},
		{"contract version", func(_ *testing.T, b *model.Bundle) {
			b.Snapshots[1].ContractVersion = model.ContractVersion + 1
		}, nil, []string{"contract"}},
		{"contract version zero", func(_ *testing.T, b *model.Bundle) {
			b.Snapshots[0].ContractVersion = 0
		}, nil, []string{"contract"}},
		{"source without snapshot or problem", func(_ *testing.T, b *model.Bundle) {
			b.Snapshots = b.Snapshots[:1]
		}, []string{"shop/front"}, nil},
		{"source without snapshot, warning problem", func(_ *testing.T, b *model.Bundle) {
			b.Snapshots = b.Snapshots[:1]
			b.Problems = []model.Problem{testProblem(model.ReasonSourceStale, "shop/front")}
		}, []string{"shop/front"}, nil},
		{"source without snapshot, problem of another source", func(_ *testing.T, b *model.Bundle) {
			b.Snapshots = b.Snapshots[:1]
			b.Problems = []model.Problem{testProblem(model.ReasonSourceUnread, "payments/api")}
		}, []string{"shop/front"}, nil},
		{"schema version", func(_ *testing.T, b *model.Bundle) { b.SchemaVersion++ },
			nil, []string{"schema", "version"}},
		{"algorithm version", func(_ *testing.T, b *model.Bundle) { b.AlgorithmVersion++ },
			nil, []string{"algorithm", "version"}},
		{"snapshot of an unlisted source", func(t *testing.T, b *model.Bundle) {
			b.Snapshots = append(b.Snapshots,
				testutil.Snapshot(t, model.ReadKey{Source: "zeta/ghost"}, "ghost.yaml", ""))
		}, nil, []string{"zeta/ghost", "snapshot"}},
		{"two snapshots for one source", func(_ *testing.T, b *model.Bundle) {
			second := b.Snapshots[0]
			second.Key.PullRequest = pr.Number
			second.PullRequest = &pr
			b.Snapshots = []model.Snapshot{b.Snapshots[0], second, b.Snapshots[1]}
		}, nil, []string{"payments/api", "snapshot"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := testValidBundle(t)
			c.change(t, &b)
			wantRejected(t, testMarshal(t, b), c.all, c.anyOf)
		})
	}
}

func TestAWSSourceIsRefused(t *testing.T) {
	aws := testutil.Snapshot(t, model.ReadKey{Source: "aws/lab"}, "aws", "")
	t.Run("with a snapshot", func(t *testing.T) {
		b := testValidBuilder(t).AWS(aws).Build(t)
		wantRejected(t, testMarshal(t, b), []string{"aws"}, nil)
	})
	t.Run("without a snapshot", func(t *testing.T) {
		b := testValidBuilder(t).AWS(aws).Problem(testProblem(model.ReasonSourceUnread, "aws/lab")).Build(t)
		b.Snapshots = slices.DeleteFunc(b.Snapshots, func(s model.Snapshot) bool { return s.Key.Source == "aws/lab" })
		wantRejected(t, testMarshal(t, b), []string{"aws"}, nil)
	})
}

func TestDigestMismatch(t *testing.T) {
	const wrong = model.Digest("sha256:0000000000000000000000000000000000000000000000000000000000000000")
	cases := map[string]func(s *model.Snapshot){
		"empty digest": func(s *model.Snapshot) { s.Digest = "" },
		"wrong digest": func(s *model.Snapshot) { s.Digest = wrong },
		"changed body": func(s *model.Snapshot) {
			s.Objects[0].Body = json.RawMessage(strings.Replace(string(s.Objects[0].Body), `"app"`, `"other"`, 1))
		},
		"object removed": func(s *model.Snapshot) { s.Objects = s.Objects[:1] },
		"problem added": func(s *model.Snapshot) {
			s.Problems = []model.Problem{testProblem(model.ReasonRenderFailed, string(s.Key.Source))}
		},
	}
	for name, change := range cases {
		// The second snapshot is broken, so the message has to pick it.
		t.Run(name, func(t *testing.T) {
			b := testValidBundle(t)
			s := &b.Snapshots[1]
			before := s.Digest
			change(s)
			computed := testDigestOf(t, *s)
			if computed == s.Digest {
				t.Fatalf("digest %s still matches %s", before, computed)
			}
			wantRejected(t, testMarshal(t, b), []string{"shop/front", string(computed)}, nil)
		})
	}
}

func TestSourceWithoutSnapshotNeedsAnInputProblem(t *testing.T) {
	levels := model.ReasonLevels()
	for _, level := range []model.ReasonLevel{model.LevelPartial, model.LevelWarning} {
		if !slices.Contains(slices.Collect(maps.Values(levels)), level) {
			t.Fatalf("no reason of level %s", level)
		}
	}
	without := func(t *testing.T, problems ...model.Problem) []byte {
		b := testValidBundle(t)
		b.Snapshots = b.Snapshots[:1]
		b.Problems = problems
		return testMarshal(t, b)
	}
	for _, reason := range slices.Sorted(maps.Keys(levels)) {
		if levels[reason] == model.LevelInput {
			continue
		}
		t.Run(string(levels[reason])+"/"+string(reason), func(t *testing.T) {
			wantRejected(t, without(t, testProblem(reason, "shop/front")), []string{"shop/front"}, nil)
		})
	}
	t.Run("partial and warning together, input elsewhere", func(t *testing.T) {
		wantRejected(t, without(t,
			testProblem(model.ReasonSourceUnread, "payments/api"),
			testProblem(model.ReasonSourceStale, "shop/front"),
			testProblem(model.ReasonWorkloadKindUnsupported, "shop/front"),
		), nil, []string{"shop/front"})
	})
}

func TestEqualProblemsAreInOrder(t *testing.T) {
	stale := func(subject, message string) model.Problem {
		return model.Problem{Reason: model.ReasonSourceStale, Subject: subject, Message: message}
	}
	cases := map[string][]model.Problem{
		"identical":          {stale("shop/front", ""), stale("shop/front", "")},
		"messages ascending": {stale("shop/front", "a"), stale("shop/front", "b")},
		"messages descending": {
			stale("shop/front", "b"), stale("shop/front", "a"),
		},
		"between others": {
			stale("payments/api", ""), stale("shop/front", ""), stale("shop/front", ""),
		},
	}
	for name, problems := range cases {
		t.Run(name, func(t *testing.T) {
			b := testValidBundle(t)
			b.Problems = problems
			wantAnalyzed(t, testMarshal(t, b), ExitOK)
		})
	}
}

func TestSourceWithoutSnapshotButUnusableReadIsPartial(t *testing.T) {
	for _, reason := range []model.ReasonCode{model.ReasonSourceUnread, model.ReasonAccessDenied} {
		t.Run(string(reason), func(t *testing.T) {
			b := testValidBundle(t)
			b.Snapshots = b.Snapshots[:1]
			b.Problems = []model.Problem{testProblem(reason, "shop/front")}
			r := testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, b), "--format", "json")
			if r.code != ExitPartial {
				t.Fatalf("exit %d, want %d; stderr %q", r.code, ExitPartial, r.stderr)
			}
			a := testDecodeAnalysis(t, r.stdout)
			if a.Status != model.AnalysisPartial {
				t.Errorf("status %q, want partial", a.Status)
			}
			if !slices.ContainsFunc(a.Problems, func(p model.Problem) bool {
				return p.Reason == reason && p.Subject == "shop/front"
			}) {
				t.Errorf("problems %v lack %s of shop/front", a.Problems, reason)
			}
			const notice = "suiro: the analysis is partial, so it is not a clean result; see its problems"
			if !testHasLine(r.stderr, notice) {
				t.Errorf("stderr %q lacks %q", r.stderr, notice)
			}
		})
	}
}
