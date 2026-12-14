#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for scripts/go-coverage, on throwaway Go modules made in the test's folder.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  cd "$BATS_TEST_TMPDIR"
}

# module <folder> <path>: a module whose package a calls package b, and whose test runs a.A only.
module() {
  mkdir -p "$1/a" "$1/b"
  printf 'module %s\n\ngo 1.22\n' "$2" >"$1/go.mod"
  printf 'package b\n\nfunc B() int { return 3 }\n' >"$1/b/b.go"
  printf 'package a\n\nimport "%s/b"\n\nfunc A() int { return b.B() }\n\nfunc Unused() int { return 2 }\n' "$2" >"$1/a/a.go"
  printf 'package a\n\nimport "testing"\n\nfunc TestA(t *testing.T) {\n\tif A() != 3 {\n\t\tt.Fatal("A")\n\t}\n}\n' >"$1/a/a_test.go"
}

@test "prints a table per module: a row per package, counting a line any test of the module runs, then the total" {
  module m example.com/m
  run "$repo/scripts/go-coverage" m
  [ "$status" -eq 0 ]
  [[ $output == *'### `m`'* ]]
  [[ $output == *'| `a` | 2 | 1 | 50.0% |'* ]]
  [[ $output == *'| `b` | 1 | 1 | 100.0% |'* ]]
  [[ $output == *'| **Total** | **3** | **2** | **66.7%** |'* ]]
}

@test "with COVERAGE_MARKDOWN set, writes the tables there too" {
  module m example.com/m
  COVERAGE_MARKDOWN=$BATS_TEST_TMPDIR/coverage.md run "$repo/scripts/go-coverage" m
  [ "$status" -eq 0 ]
  grep -qF '| `a` | 2 | 1 | 50.0% |' coverage.md
  grep -qF '### `m`' coverage.md
}

@test "runs every module after one fails, reports the ones that passed and exits 1" {
  module bad example.com/bad
  printf 'package a\n\nimport "testing"\n\nfunc TestFails(t *testing.T) { t.Fatal("no") }\n' >bad/a/fail_test.go
  module good example.com/good
  run "$repo/scripts/go-coverage" bad good
  [ "$status" -eq 1 ]
  [[ $output != *'### `bad`'* ]]
  [[ $output == *'### `good`'* ]]
}

@test "refuses to run without a module" {
  run "$repo/scripts/go-coverage"
  [ "$status" -eq 2 ]
  [[ $output == *usage* ]]
}

@test "leaves out the packages under the module's tests folder, from the table and the total" {
  module m example.com/m
  mkdir -p m/tests/live
  printf 'package main\n\nfunc main() { println(1) }\n' >m/tests/live/main.go
  run "$repo/scripts/go-coverage" m
  [ "$status" -eq 0 ]
  [[ $output != *'| `tests/live`'* ]]
  [[ $output == *'| **Total** | **3** | **2** | **66.7%** |'* ]]
}
