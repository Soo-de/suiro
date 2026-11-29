package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// profileSourcesField is the JSON name of ClusterProfile.Sources, which the
// merge computes itself.
const profileSourcesField = "sources"

// mergeProfile merges the admin profile with what the fragments reveal (step
// 2): a revealed value wins, with a problem where it differs from the admin's.
// The result shares no memory with its inputs, and its node group lists are
// sorted, without repeats and never nil.
func mergeProfile(admin model.ClusterProfile, fragments []translated) (model.ClusterProfile, []sourced, error) {
	fields, err := profileFields(admin)
	if err != nil {
		return model.ClusterProfile{}, nil, err
	}
	from := make(map[string]model.ProfileSource, len(fields))
	for name := range fields {
		from[name] = model.ProfileFromAdmin
	}
	var problems []sourced
	for _, t := range fragments {
		if t.fragment.Profile == nil {
			continue
		}
		revealed, err := profileFields(*t.fragment.Profile)
		if err != nil {
			return model.ClusterProfile{}, nil, err
		}
		for name, value := range revealed {
			if from[name] == model.ProfileFromAdmin && !bytes.Equal(fields[name], value) {
				problems = append(problems, sourced{model.Problem{
					Reason: model.ReasonProfileConflict, Subject: name,
					Message: "the admin-entered value differs from the one read",
				}, t.source.ID})
			}
			fields[name], from[name] = value, model.ProfileFromAWS
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return model.ClusterProfile{}, nil, fmt.Errorf("encode the cluster profile: %w", err)
	}
	var out model.ClusterProfile
	if err := json.Unmarshal(data, &out); err != nil {
		return model.ClusterProfile{}, nil, fmt.Errorf("read the cluster profile: %w", err)
	}
	if len(from) > 0 {
		out.Sources = from
	}
	for i := range out.NodeGroups {
		g := &out.NodeGroups[i]
		g.Subnets, g.SecurityGroups = sortedUnique(g.Subnets), sortedUnique(g.SecurityGroups)
	}
	return out, problems, nil
}

// profileFields returns the set fields of p by JSON name.
func profileFields(p model.ClusterProfile) (map[string]json.RawMessage, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("encode the cluster profile: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("read the cluster profile: %w", err)
	}
	delete(fields, profileSourcesField)
	return fields, nil
}

// sortedUnique sorts s in place, drops repeats and never returns nil.
func sortedUnique(s []string) []string {
	if s == nil {
		return []string{}
	}
	slices.Sort(s)
	return slices.Compact(s)
}
