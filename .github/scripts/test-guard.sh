#!/usr/bin/env bash
# Fails a pull request that modifies, renames or deletes an existing Go test
# file, anything under a testdata/ directory, a shared test suite package
# (storetest, apitest), a file under ui/tests/ or a recorded UI mock fixture
# (the server responses the UI is tested against; the fixture index excluded),
# or adds a Skip call, unless the PR carries the test-change-approved label.
# New test files and new fixtures are always fine.
#
# Expected results come from outside the code (documentation examples,
# netpol-analyzer, test cluster measurements), so a failing test is first assumed to be
# right. The label is given only after review shows the test itself was
# wrong, not that the code could not meet it.
set -euo pipefail

base="${BASE:?BASE must be the pull request base commit}"
approved="${APPROVED:-false}"

touched="$(git diff --name-status "$base"...HEAD -- '*_test.go' ':(glob)**/testdata/**' \
	':(glob)**/internal/store/storetest/**' ':(glob)**/internal/api/apitest/**' \
	':(glob)ui/tests/**' \
	':(glob)ui/src/mocks/fixtures/**' ':(glob,exclude)ui/src/mocks/fixtures/index.json' |
	awk '$1 ~ /^(M|D|R)/ { print $1 "\t" $2 }')"

skips="$(git diff -U0 "$base"...HEAD -- '*.go' |
	grep -E '^\+[^+]' | grep -E '\.Skip(Now|f)?\(' || true)"

# Names the functions whose lines were changed or removed, for the reviewer. A
# hunk header gives the top-level declaration a hunk starts in; new functions
# are left out.
functions="$(git -c diff.noprefix=false -c diff.golang.xfuncname='^((func|type|var|const)[ (].*)$' \
	diff -U0 "$base"...HEAD -- '*_test.go' \
	':(glob)**/internal/store/storetest/*.go' ':(glob)**/internal/api/apitest/*.go' |
	awk '
		function name(line) {
			sub(/^func (\([^)]*\) )?/, "", line)
			sub(/[^A-Za-z0-9_].*/, "", line)
			return line
		}
		/^diff / { current = ""; next }
		/^--- a\// { file = substr($0, 7); next }
		/^\+\+\+ / { next }
		/^@@ / {
			sub(/^@@ [^@]* @@ ?/, "")
			current = /^func / ? name($0) : ""
			next
		}
		/^[-+]/ {
			sign = substr($0, 1, 1)
			line = substr($0, 2)
			if (line ~ /^func /) current = sign == "-" ? name(line) : ""
			else if (line ~ /^(var|const|type|import)[ (]/) current = ""
			if (current != "" && line !~ /^(}|[ \t]*|\/\/.*)$/) print file ": " current
		}' | sort -u)"

if [[ -z "$touched" && -z "$skips" ]]; then
	echo "No existing test or test data was changed, and no Skip was added."
	exit 0
fi

if [[ -n "$touched" ]]; then
	echo "Existing tests or test data changed (M=modified, D=deleted, R=renamed):"
	echo "$touched"
fi
if [[ -n "$functions" ]]; then
	echo "Changed or removed functions in them:"
	echo "$functions"
fi
if [[ -n "$skips" ]]; then
	echo "Added Skip calls:"
	echo "$skips"
fi

if [[ "$approved" == "true" ]]; then
	echo "Approved by the test-change-approved label."
	exit 0
fi

echo "::error::This PR changes existing test files. Leave existing tests as they are and fix the code, or get the test-change-approved label after review."
exit 1
