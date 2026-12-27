-- An analysis now stores the namespaces its git sources used (usedNamespaces in
-- its document). One stored without them would narrow what an unreadable source
-- covers in the next analysis, so stored analyses are removed, not converted:
-- the next run makes them again. IDs go on; reads and read_bodies are untouched.
-- After the removal, a source that is broken at that moment covers only its
-- registered namespace until its next usable read.
TRUNCATE analyses, analysis_path_sets;
