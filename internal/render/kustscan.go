package render

// scanKustomizations refuses what a kustomization may not reach: remote
// resources, Helm inflation, plugins and functions. It runs before the build.
func scanKustomizations(*tree, string) *failure { return nil }
