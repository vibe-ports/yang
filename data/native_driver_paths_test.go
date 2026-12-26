// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeComparisonDriverResolution(t *testing.T) {
	for _, setting := range []string{"unset", "empty", "explicit", "unconfigured", "relative"} {
		t.Run(setting, func(t *testing.T) {
			t.Setenv("YANG_NATIVE_REGISTRATION_DRIVER", filepath.Join("selected", "driver"))
			t.Setenv("YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER", "")
			want := filepath.Join("selected", "driver-unmodified")
			switch setting {
			case "relative":
				t.Setenv("YANG_NATIVE_REGISTRATION_DRIVER", "./driver")
				want = "./driver-unmodified"
			case "unset":
				if err := os.Unsetenv("YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER"); err != nil {
					t.Fatal(err)
				}
			case "explicit":
				want = filepath.Join("elsewhere", "control")
				t.Setenv("YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER", want)
			case "unconfigured":
				t.Setenv("YANG_NATIVE_REGISTRATION_DRIVER", "")
				want = ""
			}
			if got := nativeComparisonDriver(); got != want {
				t.Fatalf("comparison driver=%q, want %q", got, want)
			}
		})
	}
}

// Exercise the Python field inventory replay entry with only the instrumented
// setting. Both native peers must run for unset and empty comparisons.
func TestNativeComparisonDriverFallbackCommand(t *testing.T) {
	driver := os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER")
	if driver == "" {
		t.Skip("set native drivers")
	}
	// The configured comparison may be anywhere. Stage a real sibling pair
	// before removing its explicit setting to test fallback resolution.
	directory := t.TempDir()
	for i, source := range []string{driver, nativeComparisonDriver()} {
		//nolint:gosec // Explicitly configured local test executables.
		binary, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		//nolint:gosec // Private copied test executable.
		if err := os.WriteFile(filepath.Join(directory, []string{"driver", "driver-unmodified"}[i]), binary, 0700); err != nil {
			t.Fatal(err)
		}
	}
	driver = filepath.Join(directory, "driver")
	for _, setting := range []string{"unset", "empty"} {
		t.Run(setting, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "python3", "-c", `
from evidence_test import replay
from identity import validate
script = 'root 1 c\nterm 2 1 p same\nread-instance 2 2 1\n'
left, right = replay(script), replay(script, plain=True)
assert validate(script, left) == validate(script, right)
assert any(r['event'] == 'read.selection.instance' for r in left)
assert any(r['event'] == 'read.selection.instance' for r in right)
print('comparison_driver_live_fallback: both native peers passed')
`)
			cmd.Dir = filepath.Join("..", "conformance", "oracle", "native_registration")
			for _, entry := range os.Environ() {
				if !strings.HasPrefix(entry, "YANG_NATIVE_REGISTRATION_DRIVER=") && !strings.HasPrefix(entry, "YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER=") {
					cmd.Env = append(cmd.Env, entry)
				}
			}
			cmd.Env = append(cmd.Env, "YANG_NATIVE_REGISTRATION_DRIVER="+driver)
			if setting == "empty" {
				cmd.Env = append(cmd.Env, "YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER=")
			}
			out, err := nativeCommandOutput(cmd)
			if err != nil || !strings.Contains(string(out), "comparison_driver_live_fallback") || strings.Contains(string(out), "--- SKIP:") {
				t.Fatalf("single-variable Python replay: %v\n%s", err, out)
			}
			t.Logf("%s comparison: Go/Python replay passed with both native peers", setting)
		})
	}
}

func TestNativeComparisonDriverSeparateDirectories(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	directory := t.TempDir()
	paths := make([]string, 2)
	for i, original := range []string{os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), nativeComparisonDriver()} {
		parent := filepath.Join(directory, []string{"primary", "comparison"}[i])
		if err := os.Mkdir(parent, 0700); err != nil {
			t.Fatal(err)
		}
		//nolint:gosec // Configured native test executables.
		binary, err := os.ReadFile(original)
		if err != nil {
			t.Fatal(err)
		}
		paths[i] = filepath.Join(parent, "selected-driver")
		//nolint:gosec // Private copied test executable.
		if err := os.WriteFile(paths[i], binary, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// No sibling exists at the primary location. The fallback tests must stage
	// the explicit comparison rather than silently selecting an original sibling.
	t.Setenv("YANG_NATIVE_REGISTRATION_DRIVER", paths[0])
	t.Setenv("YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER", paths[1])
	if got := nativeComparisonDriver(); got != paths[1] {
		t.Fatalf("comparison=%q want=%q", got, paths[1])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	//nolint:gosec // Current test executable with fixed regression selectors.
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestNative(ComparisonDriverFallbackCommand|EvidenceEntryContracts)$/(test_empty_cli|unset|empty)$")
	out, err := nativeCommandOutput(cmd)
	if err != nil || strings.Contains(string(out), "--- SKIP:") {
		t.Fatalf("separate comparison directory: %v\n%s", err, out)
	}
	for _, expected := range []string{"TestNativeComparisonDriverFallbackCommand/unset", "TestNativeComparisonDriverFallbackCommand/empty", "TestNativeEvidenceEntryContracts/test_empty_cli"} {
		if !strings.Contains(string(out), "--- PASS: "+expected) {
			t.Fatalf("missing regression %s\n%s", expected, out)
		}
	}
}

func TestNativeComparisonDriverRelativeChild(t *testing.T) {
	directory := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(directory, "elsewhere", "driver"), filepath.Join(directory, "driver")); err != nil {
		t.Fatal(err)
	}
	primary, err := filepath.Rel(cwd, filepath.Join(directory, "driver"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("YANG_NATIVE_REGISTRATION_DRIVER", primary)
	for _, comparison := range []string{"", filepath.Join("second", "plain")} {
		t.Setenv("YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER", comparison)
		want, err := filepath.Abs(nativeComparisonDriver())
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("python3", "-c", "from drivers import comparison_driver; print(comparison_driver())")
		cmd.Dir = filepath.Join("..", "conformance", "oracle", "native_registration")
		out, err := nativeCommandOutput(cmd)
		if err != nil || string(out) != want+"\n" {
			t.Fatalf("relative comparison %q want %q: %v", out, want, err)
		}
	}
}
