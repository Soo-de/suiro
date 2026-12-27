package storetest

import (
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

func TestFixturesAreValid(t *testing.T) {
	for name, fixture := range map[string]func() testutil.Listed{"Lab": Lab, "Failed": Failed} {
		t.Run(name, func(t *testing.T) {
			if err := fixture().Validate(); err != nil {
				t.Errorf("Validate = %v, want nil", err)
			}
		})
	}
}

func TestFixturesAreFresh(t *testing.T) {
	a := Lab()
	a.Endpoints[1].Name = "changed"
	a.Paths[5].Reasons[0] = model.ReasonAnalysisTimeout
	b := Lab()
	if b.Endpoints[1].Name != "db" || b.Paths[5].Reasons[0] != model.ReasonIPBlockPodMatchUnknown {
		t.Error("a change to one Lab() value shows in the next")
	}
}
