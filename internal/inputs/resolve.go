package inputs

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// resolve decides which valid versions come into force. A record in conflict
// with others stays only when it was in force before (it is the incumbent);
// with no incumbent every record involved is left out. It returns the reason
// each left-out path is out and the key of each path in force. Cost
// O(files log files).
func resolve(files map[string]*folderFile, before map[string]recordKey) (map[string]string, map[string]recordKey) {
	leftOut := map[string]string{}
	var envs, apps []string // paths, sorted
	for _, p := range sortedKeys(files) {
		switch g := files[p].valid; {
		case g == nil:
		case g.env != nil:
			envs = append(envs, p)
		default:
			apps = append(apps, p)
		}
	}
	key := func(p string) recordKey { return files[p].valid.key() }

	// Environment names.
	envs = settle(groupBy(envs, func(p string) string { return key(p).name }),
		func(p string, k recordKey) bool { return k.kind == model.EnvironmentFileKind && k.name == key(p).name },
		before, leftOut,
		func(name, incumbent string) string {
			return fmt.Sprintf("environment %q is already declared by %s", name, incumbent)
		},
		func(name, others string) string {
			return fmt.Sprintf("environment %q is also declared by %s", name, others)
		})

	// The one environment with cluster set.
	var clustered []string
	for _, p := range envs {
		if key(p).cluster {
			clustered = append(clustered, p)
		}
	}
	if len(clustered) > 1 {
		settle(map[string][]string{"": clustered},
			func(_ string, k recordKey) bool { return k.kind == model.EnvironmentFileKind && k.cluster },
			before, leftOut,
			func(_, incumbent string) string { return "cluster is already set by " + incumbent },
			func(_, others string) string { return "cluster is also set by " + others })
		envs = slices.DeleteFunc(envs, func(p string) bool { return leftOut[p] != "" })
	}
	inForceEnv := make(map[string]bool, len(envs))
	for _, p := range envs {
		inForceEnv[key(p).name] = true
	}

	// Applications whose environment is out leave with it.
	apps = slices.DeleteFunc(apps, func(p string) bool {
		env := files[p].valid.app.Environment
		if inForceEnv[env] {
			return false
		}
		leftOut[p] = fmt.Sprintf("environment %q is not in force", env)
		return true
	})

	// Application source IDs.
	apps = settle(groupBy(apps, func(p string) string { return key(p).name }),
		func(p string, k recordKey) bool { return k.kind == model.ApplicationFileKind && k.name == key(p).name },
		before, leftOut,
		func(id, incumbent string) string {
			return fmt.Sprintf("source ID %q is already used by %s", id, incumbent)
		},
		func(id, others string) string { return fmt.Sprintf("source ID %q is also used by %s", id, others) })

	inForce := make(map[string]recordKey, len(envs)+len(apps))
	for _, p := range slices.Concat(envs, apps) {
		inForce[p] = key(p)
	}
	return leftOut, inForce
}

// groupBy groups the sorted paths by group; each group stays sorted.
func groupBy(paths []string, group func(string) string) map[string][]string {
	out := map[string][]string{}
	for _, p := range paths {
		out[group(p)] = append(out[group(p)], p)
	}
	return out
}

// settle resolves each group of conflicting paths: a lone path stays; else
// the incumbent, the path whose key before matched, stays and the others
// are told so; else all are out, each naming the others. It records reasons
// in leftOut and returns the paths that stay, sorted.
func settle(groups map[string][]string, incumbent func(p string, before recordKey) bool,
	before map[string]recordKey, leftOut map[string]string,
	already, also func(group, paths string) string,
) []string {
	var stay []string
	for _, g := range sortedKeys(groups) {
		paths := groups[g]
		if len(paths) == 1 {
			stay = append(stay, paths[0])
			continue
		}
		in := slices.IndexFunc(paths, func(p string) bool {
			k, ok := before[p]
			return ok && incumbent(p, k)
		})
		for i, p := range paths {
			switch {
			case i == in:
				stay = append(stay, p)
			case in >= 0:
				leftOut[p] = already(g, paths[in])
			default:
				others := slices.Concat(paths[:i], paths[i+1:])
				leftOut[p] = also(g, strings.Join(others, ", "))
			}
		}
	}
	slices.Sort(stay)
	return stay
}
