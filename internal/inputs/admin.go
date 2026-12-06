package inputs

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// profileSourcesField is the JSON name of ClusterProfile.Sources.
const profileSourcesField = "sources"

// adminPart returns the fields of p that keep accepts, by JSON name, as the
// admin profile that core merges: Sources is nil and each node group's
// Subnets and SecurityGroups are sorted, without repeats and never nil, as
// core's merged profile has them. The result shares no memory with p.
func adminPart(p model.ClusterProfile, keep func(field string) bool) (model.ClusterProfile, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return model.ClusterProfile{}, fmt.Errorf("inputs: encode the cluster profile: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return model.ClusterProfile{}, fmt.Errorf("inputs: read the cluster profile: %w", err)
	}
	delete(fields, profileSourcesField)
	for name := range fields {
		if !keep(name) {
			delete(fields, name)
		}
	}
	if data, err = json.Marshal(fields); err != nil {
		return model.ClusterProfile{}, fmt.Errorf("inputs: encode the cluster profile: %w", err)
	}
	var out model.ClusterProfile
	if err := json.Unmarshal(data, &out); err != nil {
		return model.ClusterProfile{}, fmt.Errorf("inputs: read the cluster profile: %w", err)
	}
	for i := range out.NodeGroups {
		g := &out.NodeGroups[i]
		g.Subnets, g.SecurityGroups = sortedNonNil(g.Subnets), sortedNonNil(g.SecurityGroups)
	}
	return out, nil
}

// sortedNonNil sorts list in place, drops repeats and never returns nil.
func sortedNonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	slices.Sort(list)
	return slices.Compact(list)
}
