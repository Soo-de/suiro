package memory_test

import (
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

var _ store.AnalysisStore = (*memory.Store)(nil)

func TestStore(t *testing.T) {
	storetest.TestAnalysisStore(t, func(*testing.T) store.AnalysisStore { return memory.New(time.Now) })
}

func TestCreatedAtIsTheClockInUTCToTheMicrosecond(t *testing.T) {
	zone := time.FixedZone("UTC+3", 3*60*60)
	s := memory.New(func() time.Time { return time.Date(2030, 5, 6, 10, 8, 9, 123456789, zone) })
	want := time.Date(2030, 5, 6, 7, 8, 9, 123456000, time.UTC)

	id := testSave(t, s, storetest.Lab())
	got, err := s.Analysis(t.Context(), id)
	if err != nil {
		t.Fatalf("Analysis: %v", err)
	}
	if !got.CreatedAt.Equal(want) || got.CreatedAt.Location() != time.UTC {
		t.Errorf("createdAt = %v, want %v", got.CreatedAt, want)
	}
}

func TestDefaultPageLimit(t *testing.T) {
	for _, c := range []struct {
		name        string
		paths       int
		limit, want int
		more        bool
	}{
		{"fewer than the default", 199, 0, 199, false},
		{"exactly the default", 200, 0, 200, false},
		{"one past the default", 201, 0, 200, true},
		{"a limit above the default", 201, 500, 201, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := memory.New(time.Now)
			id := testSave(t, s, testManyPaths(c.paths))
			page, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{Limit: c.limit})
			if err != nil {
				t.Fatalf("Paths: %v", err)
			}
			if len(page.Paths) != c.want || page.More != c.more {
				t.Errorf("%d paths, More = %t; want %d, %t", len(page.Paths), page.More, c.want, c.more)
			}
		})
	}
}

func TestErrorTexts(t *testing.T) {
	s := memory.New(time.Now)
	id := testSave(t, s, storetest.Lab())
	ctx := t.Context()
	const repo = "https://github.com/example/shop"

	_, err := s.Analysis(ctx, id+7000)
	wantText(t, err, "memory: analysis "+testItoa(id+7000)+": store: not found", store.ErrNotFound)
	_, err = s.Paths(ctx, id+7000, store.PathFilter{}, store.Page{})
	wantText(t, err, "memory: analysis "+testItoa(id+7000)+": store: not found", store.ErrNotFound)
	_, err = s.LatestBaseline(ctx, "prod")
	wantText(t, err, `memory: no baseline of "prod": store: not found`, store.ErrNotFound)
	_, err = s.LatestPullRequest(ctx, "lab", repo, 7)
	wantText(t, err, `memory: no analysis of pull request `+repo+`#7 in "lab": store: not found`, store.ErrNotFound)
	_, err = s.Paths(ctx, id, store.PathFilter{}, store.Page{Limit: -1})
	wantText(t, err, "memory: negative page limit", nil)

	// The third path's source comes before that of the first two.
	invalid := storetest.Lab()
	invalid.Paths = slices.Concat(invalid.Paths[2:3], invalid.Paths[:2], invalid.Paths[3:])
	a := invalid.ToModel(t)
	_, err = s.SaveAnalysis(ctx, a)
	wantText(t, err, "memory: save analysis: "+pathset.Validate(a).Error(), nil)
}

// wantText checks err's message and, when wrapped is not nil, that err wraps it.
func wantText(t *testing.T, err error, text string, wrapped error) {
	t.Helper()
	if err == nil {
		t.Errorf("error = nil, want %q", text)
		return
	}
	if err.Error() != text {
		t.Errorf("error = %q, want %q", err, text)
	}
	if wrapped != nil && !errors.Is(err, wrapped) {
		t.Errorf("error %q does not wrap %q", err, wrapped)
	}
}

func testSave(t *testing.T, s *memory.Store, a testutil.Listed) model.AnalysisID {
	t.Helper()
	id, err := s.SaveAnalysis(t.Context(), a.ToModel(t))
	if err != nil {
		t.Fatalf("SaveAnalysis: %v", err)
	}
	return id
}

func testItoa(id model.AnalysisID) string { return strconv.FormatInt(int64(id), 10) }

// testManyPaths is Lab with n paths from the api to the database, one per port.
func testManyPaths(n int) testutil.Listed {
	a := storetest.Lab()
	a.Paths = make([]model.Path, n)
	for i := range a.Paths {
		port := uint16(1000 + i)
		a.Paths[i] = model.Path{
			Key: model.PathKey{
				Source: storetest.LabAPI, Destination: storetest.LabDB,
				Ports: model.PortRange{Protocol: model.ProtocolTCP, From: port, To: port},
			},
			Verdict: model.Allow,
		}
	}
	return a
}
